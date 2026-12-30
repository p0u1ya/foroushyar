package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
	"github.com/foroushyar/foroushyar/core/internal/payments"
)

// --- delivery details -------------------------------------------------------

var iranMobileRe = regexp.MustCompile(`^09\d{9}$`)

// normalizePhone accepts Persian/Arabic digits, spaces, dashes and the usual
// +98 / 0098 / 98 prefixes, and returns the canonical 09xxxxxxxxx form.
func normalizePhone(raw string) (string, bool) {
	digits := make([]byte, 0, 12)
	for _, r := range jalali.NormalizeDigits(strings.TrimSpace(raw)) {
		if r >= '0' && r <= '9' {
			digits = append(digits, byte(r))
		}
	}
	d := string(digits)
	switch {
	case strings.HasPrefix(d, "0098"):
		d = "0" + d[4:]
	case strings.HasPrefix(d, "98") && len(d) == 12:
		d = "0" + d[2:]
	case strings.HasPrefix(d, "9") && len(d) == 10:
		d = "0" + d
	}
	if !iranMobileRe.MatchString(d) {
		return "", false
	}
	return d, true
}

// deliveryMissing lists the delivery fields that still have to be collected
// before a physical-goods order can be placed.
func deliveryMissing(name, phone, address string) []string {
	missing := make([]string, 0, 3)
	if strings.TrimSpace(name) == "" {
		missing = append(missing, "recipient_name")
	}
	if strings.TrimSpace(phone) == "" {
		missing = append(missing, "phone")
	}
	if strings.TrimSpace(address) == "" {
		missing = append(missing, "address")
	}
	return missing
}

// toolSetDeliveryInfo stores the recipient name, phone and address on the
// conversation draft. Validation problems come back as ok=true with saved=false
// so the agent can ask the customer again instead of escalating.
func (s *Server) toolSetDeliveryInfo(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		RecipientName string `json:"recipient_name"`
		Phone         string `json:"phone"`
		City          string `json:"city"`
		Address       string `json:"address"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "set_delivery_info", req, func() (any, error) {
		ctx := r.Context()
		name := truncateRunes(strings.TrimSpace(req.RecipientName), 80)
		city := truncateRunes(strings.TrimSpace(req.City), 60)
		address := truncateRunes(strings.TrimSpace(req.Address), 400)
		if len([]rune(name)) < 2 {
			return map[string]any{"saved": false, "reason": "invalid_name", "message": "نام گیرنده را کامل‌تر بفرمایید."}, nil
		}
		phone, ok := normalizePhone(req.Phone)
		if !ok {
			return map[string]any{"saved": false, "reason": "invalid_phone", "message": "شماره تماس معتبر نیست؛ لطفاً شماره موبایل ۱۱ رقمی که با ۰۹ شروع می‌شود بفرستید."}, nil
		}
		if len([]rune(address)) < 5 {
			return map[string]any{"saved": false, "reason": "invalid_address", "message": "آدرس ارسال را کامل‌تر بفرمایید (شهر، خیابان و پلاک)."}, nil
		}
		tag, err := s.pool.Exec(ctx, `
			UPDATE conversations SET delivery_name=$3, delivery_phone=$4, delivery_city=$5, delivery_address=$6
			WHERE id=$1 AND business_id=$2`, c.Cid, c.Bid, name, phone, city, address)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, terr(http.StatusNotFound, "conversation_not_found", "گفتگو یافت نشد")
		}
		return map[string]any{
			"saved":    true,
			"delivery": map[string]any{"recipient_name": name, "phone": phone, "city": city, "address": address},
			"message":  "اطلاعات ارسال ثبت شد.",
		}, nil
	})
	s.writeToolResult(w, r.Context(), c, "set_delivery_info", req, data, cached, start, err)
}

// --- stock helpers ----------------------------------------------------------

const insertOutboundMessageSQL = `
	INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,idempotency_key,delivery_status)
	VALUES($1,$2,$3,'outbound','agent',$4,'text',$5,'pending')
	ON CONFLICT (business_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`

func (s *Server) deliverByIdem(ctx context.Context, businessID, idemKey string) {
	var msgID string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM messages WHERE business_id=$1 AND idempotency_key=$2`, businessID, idemKey).Scan(&msgID); err == nil {
		_ = s.deliverStoredMessage(ctx, businessID, msgID)
	}
}

// restoreOrderStock returns every product line of the order to the catalog.
func restoreOrderStock(ctx context.Context, tx pgx.Tx, businessID, orderID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE catalog_items c SET stock = c.stock + oi.quantity, updated_at = now()
		FROM order_items oi
		WHERE oi.order_id=$1 AND oi.business_id=$2 AND c.id=oi.catalog_item_id AND c.business_id=$2 AND c.kind='product'`,
		orderID, businessID)
	return err
}

// retakeOrderStock takes the stock again for an order whose payment arrived
// after expiry. It is all-or-nothing: the caller passes a transaction (or
// savepoint) and rolls it back when false is returned.
func retakeOrderStock(ctx context.Context, tx pgx.Tx, businessID, orderID string) (bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT oi.catalog_item_id, oi.quantity
		FROM order_items oi
		JOIN catalog_items c ON c.id=oi.catalog_item_id AND c.business_id=oi.business_id
		WHERE oi.order_id=$1 AND oi.business_id=$2 AND c.kind='product'
		ORDER BY oi.catalog_item_id
		FOR UPDATE OF c`, orderID, businessID)
	if err != nil {
		return false, err
	}
	type item struct {
		id  string
		qty int
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.qty); err != nil {
			rows.Close()
			return false, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, it := range items {
		tag, err := tx.Exec(ctx, `UPDATE catalog_items SET stock=stock-$1, updated_at=now() WHERE id=$2 AND business_id=$3 AND stock >= $1`, it.qty, it.id, businessID)
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() == 0 {
			return false, nil
		}
	}
	return true, nil
}

// --- order expiry and payment reconciliation sweeper ------------------------

func (s *Server) orderLoop(ctx context.Context) {
	interval := s.cfg.OrderSweepInterval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	initial := time.NewTimer(8 * time.Second)
	defer initial.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-initial.C:
			s.orderSweepAndLog(ctx)
		case <-ticker.C:
			s.orderSweepAndLog(ctx)
		}
	}
}

func (s *Server) orderSweepAndLog(ctx context.Context) {
	now := s.now()
	if n, err := s.ExpireUnpaidOrders(ctx, now); err != nil {
		s.log.Warn("order expiry sweep failed", "error", err.Error())
	} else if n > 0 {
		s.log.Info("expired unpaid orders", "count", n)
	}
	if n, err := s.ReconcilePayments(ctx, now); err != nil {
		s.log.Warn("payment reconciliation failed", "error", err.Error())
	} else if n > 0 {
		s.log.Info("reconciled pending payments", "count", n)
	}
	if n, err := s.SendAppointmentReminders(ctx, now); err != nil {
		s.log.Warn("appointment reminder sweep failed", "error", err.Error())
	} else if n > 0 {
		s.log.Info("appointment reminders sent", "count", n)
	}
}

// ExpireUnpaidOrders cancels pending_payment orders past their deadline,
// restores their stock and tells the customer. Safe to run repeatedly.
func (s *Server) ExpireUnpaidOrders(ctx context.Context, now time.Time) (int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM orders
		WHERE status='pending_payment' AND expires_at IS NOT NULL AND expires_at < $1
		ORDER BY expires_at LIMIT 200`, now)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	expired := 0
	for _, id := range ids {
		ok, err := s.expireOrder(ctx, id, now)
		if err != nil {
			return expired, err
		}
		if ok {
			expired++
		}
	}
	return expired, nil
}

func (s *Server) expireOrder(ctx context.Context, orderID string, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var businessID, convID, status string
	err = tx.QueryRow(ctx, `SELECT business_id, conversation_id, status FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(&businessID, &convID, &status)
	if dbNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if status != "pending_payment" {
		return false, nil
	}
	if err := restoreOrderStock(ctx, tx, businessID, orderID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE orders SET status='cancelled', cancelled_at=$2 WHERE id=$1 AND business_id=$3`, orderID, now, businessID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET status='cancelled' WHERE order_id=$1 AND business_id=$2 AND status='pending'`, orderID, businessID); err != nil {
		return false, err
	}
	msg := "مهلت پرداخت سفارش شما به پایان رسید و سفارش لغو شد. اگر هنوز مایل به خرید هستید، کافی است دوباره سفارش را ثبت کنیم."
	if _, err := tx.Exec(ctx, insertOutboundMessageSQL, uuid.NewString(), businessID, convID, msg, "order_expired:"+orderID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE conversations SET stage=CASE WHEN stage='order_placed' THEN 'negotiating' ELSE stage END, last_message_at=now() WHERE id=$1 AND business_id=$2`, convID, businessID); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	s.logEvent(ctx, businessID, convID, "", "order_expired", "", map[string]any{"order_id": orderID})
	s.deliverByIdem(ctx, businessID, "order_expired:"+orderID)
	return true, nil
}

// ReconcilePayments asks the gateway about payments that are still pending well
// after creation (e.g. the customer closed the tab before the callback). Only
// providers with a server-side verify are reconciled; the test provider is not.
func (s *Server) ReconcilePayments(ctx context.Context, now time.Time) (int, error) {
	if s.pay.Name() != "zarinpal" {
		return 0, nil
	}
	cutoff := now.Add(-s.cfg.PaymentReconcileAfter)
	rows, err := s.pool.Query(ctx, `
		SELECT id, payment_token, authority, amount_toman FROM payments
		WHERE provider='zarinpal' AND status='pending' AND authority <> '' AND created_at < $1
		ORDER BY created_at LIMIT 50`, cutoff)
	if err != nil {
		return 0, err
	}
	type pending struct {
		id, token, authority string
		amount               int64
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.token, &p.authority, &p.amount); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	paid := 0
	for _, p := range list {
		vr, err := s.pay.Verify(ctx, payments.VerifyRequest{Authority: p.authority, AmountToman: p.amount})
		if err != nil || !vr.Paid {
			continue // not paid yet (or gateway unreachable): the expiry sweep decides its fate
		}
		if _, _, _, err := s.completePayment(ctx, p.id, p.token, vr.Reference); err != nil {
			s.log.Warn("reconcile payment failed", "payment_id", p.id, "error", err.Error())
			continue
		}
		paid++
	}
	return paid, nil
}

// --- owner API: orders ------------------------------------------------------

type orderItemDTO struct {
	Name           string `json:"name"`
	Quantity       int    `json:"quantity"`
	UnitPriceToman int64  `json:"unit_price_toman"`
	LineTotalToman int64  `json:"line_total_toman"`
	LineTotalLabel string `json:"line_total_label"`
}

type orderDTO struct {
	ID               string         `json:"id"`
	Status           string         `json:"status"`
	ConversationID   string         `json:"conversation_id"`
	ContactName      string         `json:"contact_name"`
	SubtotalToman    int64          `json:"subtotal_toman"`
	DiscountPercent  int            `json:"discount_percent"`
	DiscountToman    int64          `json:"discount_toman"`
	TotalToman       int64          `json:"total_toman"`
	TotalLabel       string         `json:"total_label"`
	RecipientName    string         `json:"recipient_name"`
	RecipientPhone   string         `json:"recipient_phone"`
	ShippingCity     string         `json:"shipping_city"`
	ShippingAddress  string         `json:"shipping_address"`
	Items            []orderItemDTO `json:"items"`
	FlaggedForReview bool           `json:"flagged_for_review"`
	ReviewReason     string         `json:"review_reason"`
	CreatedAt        time.Time      `json:"created_at"`
	PaidAt           *time.Time     `json:"paid_at"`
	ExpiresAt        *time.Time     `json:"expires_at"`
	CancelledAt      *time.Time     `json:"cancelled_at"`
	FulfilledAt      *time.Time     `json:"fulfilled_at"`
}

type orderFilter struct {
	Status         string
	FlaggedOnly    bool
	ConversationID string
	OrderID        string
	Limit          int
}

const orderColumns = `o.id, o.status, o.conversation_id, ct.name, o.subtotal_toman, o.discount_percent, o.discount_toman,
	o.total_toman, o.recipient_name, o.recipient_phone, o.shipping_city, o.shipping_address,
	o.flagged_for_review, o.review_reason, o.created_at, o.paid_at, o.expires_at, o.cancelled_at, o.fulfilled_at`

func (s *Server) listOrders(ctx context.Context, businessID string, f orderFilter) ([]orderDTO, error) {
	where := []string{"o.business_id=$1"}
	args := []any{businessID}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, "o.status=$"+strconv.Itoa(len(args)))
	}
	if f.FlaggedOnly {
		where = append(where, "o.flagged_for_review=true")
	}
	if f.ConversationID != "" {
		args = append(args, f.ConversationID)
		where = append(where, "o.conversation_id=$"+strconv.Itoa(len(args)))
	}
	if f.OrderID != "" {
		args = append(args, f.OrderID)
		where = append(where, "o.id=$"+strconv.Itoa(len(args)))
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	args = append(args, limit)
	query := `
		SELECT ` + orderColumns + `
		FROM orders o
		JOIN conversations c ON c.id=o.conversation_id AND c.business_id=o.business_id
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY o.created_at DESC
		LIMIT $` + strconv.Itoa(len(args))
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	orders := []orderDTO{}
	for rows.Next() {
		var o orderDTO
		if err := rows.Scan(&o.ID, &o.Status, &o.ConversationID, &o.ContactName, &o.SubtotalToman, &o.DiscountPercent,
			&o.DiscountToman, &o.TotalToman, &o.RecipientName, &o.RecipientPhone, &o.ShippingCity, &o.ShippingAddress,
			&o.FlaggedForReview, &o.ReviewReason, &o.CreatedAt, &o.PaidAt, &o.ExpiresAt, &o.CancelledAt, &o.FulfilledAt); err != nil {
			rows.Close()
			return nil, err
		}
		o.TotalLabel = jalali.FormatToman(o.TotalToman)
		o.Items = []orderItemDTO{}
		orders = append(orders, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return orders, nil
	}
	index := make(map[string]int, len(orders))
	placeholders := make([]string, 0, len(orders))
	itemArgs := make([]any, 0, len(orders)+1)
	itemArgs = append(itemArgs, businessID)
	for i, o := range orders {
		index[o.ID] = i
		itemArgs = append(itemArgs, o.ID)
		placeholders = append(placeholders, "$"+strconv.Itoa(i+2))
	}
	itemRows, err := s.pool.Query(ctx, `
		SELECT order_id, name, quantity, unit_price_toman, line_total_toman
		FROM order_items WHERE business_id=$1 AND order_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY name`, itemArgs...)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var orderID string
		var it orderItemDTO
		if err := itemRows.Scan(&orderID, &it.Name, &it.Quantity, &it.UnitPriceToman, &it.LineTotalToman); err != nil {
			return nil, err
		}
		it.LineTotalLabel = jalali.FormatToman(it.LineTotalToman)
		if i, ok := index[orderID]; ok {
			orders[i].Items = append(orders[i].Items, it)
		}
	}
	return orders, itemRows.Err()
}

func (s *Server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	q := r.URL.Query()
	filter := orderFilter{ConversationID: strings.TrimSpace(q.Get("conversation_id")), FlaggedOnly: q.Get("flagged") == "true"}
	switch status := q.Get("status"); status {
	case "pending_payment", "paid", "fulfilled", "cancelled":
		filter.Status = status
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		filter.Limit = n
	}
	orders, err := s.listOrders(r.Context(), id.BusinessID, filter)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت سفارش‌ها")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": orders, "count": len(orders)})
}

// handleCancelOrder cancels an unpaid order and returns its stock to the
// catalog. Paid or fulfilled orders cannot be cancelled here.
func (s *Server) handleCancelOrder(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	orderID := urlParam(r, "id")
	if _, err := uuid.Parse(orderID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه سفارش نامعتبر است")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ارتباط با پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)
	var status, convID string
	err = tx.QueryRow(ctx, `SELECT status, conversation_id FROM orders WHERE id=$1 AND business_id=$2 FOR UPDATE`, orderID, id.BusinessID).Scan(&status, &convID)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "سفارش یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت سفارش")
		return
	}
	switch status {
	case "cancelled":
		writeErr(w, http.StatusConflict, "already_cancelled", "این سفارش قبلاً لغو شده است")
		return
	case "paid", "fulfilled":
		writeErr(w, http.StatusConflict, "paid_order_cannot_be_cancelled", "سفارش پرداخت‌شده از این‌جا قابل لغو نیست.")
		return
	case "pending_payment":
	default:
		writeErr(w, http.StatusConflict, "invalid_state", "وضعیت سفارش اجازه لغو نمی‌دهد")
		return
	}
	now := s.now()
	if err := restoreOrderStock(ctx, tx, id.BusinessID, orderID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در بازگردانی موجودی")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE orders SET status='cancelled', cancelled_at=$2 WHERE id=$1 AND business_id=$3`, orderID, now, id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در لغو سفارش")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET status='cancelled' WHERE order_id=$1 AND business_id=$2 AND status='pending'`, orderID, id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در لغو پرداخت")
		return
	}
	msg := "سفارش شما توسط فروشگاه لغو شد. اگر سوالی دارید همین‌جا بپرسید."
	if _, err := tx.Exec(ctx, insertOutboundMessageSQL, uuid.NewString(), id.BusinessID, convID, msg, "order_cancelled:"+orderID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت پیام")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت لغو سفارش")
		return
	}
	s.logEvent(ctx, id.BusinessID, convID, "", "order_cancelled", "", map[string]any{"order_id": orderID, "by_user": id.UserID})
	s.deliverByIdem(ctx, id.BusinessID, "order_cancelled:"+orderID)
	s.writeOrderResult(w, ctx, id.BusinessID, orderID)
}

// handleFulfillOrder marks a paid order as fulfilled (handed over / shipped).
func (s *Server) handleFulfillOrder(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	orderID := urlParam(r, "id")
	if _, err := uuid.Parse(orderID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه سفارش نامعتبر است")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ارتباط با پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)
	var status, convID string
	err = tx.QueryRow(ctx, `SELECT status, conversation_id FROM orders WHERE id=$1 AND business_id=$2 FOR UPDATE`, orderID, id.BusinessID).Scan(&status, &convID)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "سفارش یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت سفارش")
		return
	}
	if status != "paid" {
		writeErr(w, http.StatusConflict, "invalid_state", "فقط سفارش پرداخت‌شده را می‌توان تحویل‌شده کرد")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE orders SET status='fulfilled', fulfilled_at=$2 WHERE id=$1 AND business_id=$3`, orderID, s.now(), id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت تحویل سفارش")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت تحویل سفارش")
		return
	}
	s.logEvent(ctx, id.BusinessID, convID, "", "order_fulfilled", "", map[string]any{"order_id": orderID, "by_user": id.UserID})
	s.writeOrderResult(w, ctx, id.BusinessID, orderID)
}

func (s *Server) writeOrderResult(w http.ResponseWriter, ctx context.Context, businessID, orderID string) {
	orders, err := s.listOrders(ctx, businessID, orderFilter{OrderID: orderID, Limit: 1})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن سفارش")
		return
	}
	if len(orders) == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "سفارش یافت نشد")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": orders[0]})
}
