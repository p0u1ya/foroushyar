package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
	"github.com/foroushyar/foroushyar/core/internal/payments"
)

type orderItemView struct {
	ItemID         string `json:"item_id"`
	Name           string `json:"name"`
	Quantity       int    `json:"quantity"`
	UnitPriceToman int64  `json:"unit_price_toman"`
	UnitPriceLabel string `json:"unit_price_label"`
	LineTotalToman int64  `json:"line_total_toman"`
	LineTotalLabel string `json:"line_total_label"`
}

type orderView struct {
	OrderID         string          `json:"order_id"`
	Status          string          `json:"status"`
	SubtotalToman   int64           `json:"subtotal_toman"`
	SubtotalLabel   string          `json:"subtotal_label"`
	DiscountPercent int             `json:"discount_percent"`
	DiscountToman   int64           `json:"discount_toman"`
	DiscountLabel   string          `json:"discount_label"`
	TotalToman      int64           `json:"total_toman"`
	TotalLabel      string          `json:"total_label"`
	Items           []orderItemView `json:"items"`
	PaymentRequired bool            `json:"payment_required"`
	Paid            bool            `json:"paid"`
	ExpiresAt       *time.Time      `json:"expires_at,omitempty"`
	RecipientName   string          `json:"recipient_name,omitempty"`
	RecipientPhone  string          `json:"recipient_phone,omitempty"`
	ShippingCity    string          `json:"shipping_city,omitempty"`
	ShippingAddress string          `json:"shipping_address,omitempty"`
}

func (s *Server) toolPlaceOrder(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct{}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "place_order", req, func() (any, error) {
		ctx := r.Context()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, c.Cid); err != nil {
			return nil, err
		}
		var contactID, deliveryName, deliveryPhone, deliveryCity, deliveryAddress string
		if err := tx.QueryRow(ctx, `
			SELECT contact_id, delivery_name, delivery_phone, delivery_city, delivery_address
			FROM conversations WHERE id=$1 AND business_id=$2`, c.Cid, c.Bid).
			Scan(&contactID, &deliveryName, &deliveryPhone, &deliveryCity, &deliveryAddress); err != nil {
			if dbNotFound(err) {
				return nil, terr(http.StatusNotFound, "conversation_not_found", "گفتگو یافت نشد")
			}
			return nil, err
		}
		var cartID string
		err = tx.QueryRow(ctx, `SELECT id FROM carts WHERE business_id=$1 AND conversation_id=$2 AND status='open' FOR UPDATE`, c.Bid, c.Cid).Scan(&cartID)
		if dbNotFound(err) {
			return map[string]any{"placed": false, "reason": "empty_cart", "message": "سبد خرید خالی است."}, nil
		}
		if err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `
			SELECT ci.catalog_item_id, ci.quantity, c.name, c.price_toman, c.stock, c.active, c.kind, c.requires_shipping
			FROM cart_items ci
			JOIN catalog_items c ON c.id=ci.catalog_item_id AND c.business_id=ci.business_id
			WHERE ci.cart_id=$1 AND ci.business_id=$2
			ORDER BY ci.created_at
			FOR UPDATE OF c`, cartID, c.Bid)
		if err != nil {
			return nil, err
		}
		type line struct {
			itemID           string
			name             string
			quantity         int
			price            int64
			stock            *int
			active           bool
			kind             string
			requiresShipping bool
		}
		var lines []line
		for rows.Next() {
			var l line
			if err := rows.Scan(&l.itemID, &l.quantity, &l.name, &l.price, &l.stock, &l.active, &l.kind, &l.requiresShipping); err != nil {
				rows.Close()
				return nil, err
			}
			lines = append(lines, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(lines) == 0 {
			return map[string]any{"placed": false, "reason": "empty_cart", "message": "سبد خرید خالی است."}, nil
		}
		var subtotal int64
		needsShipping := false
		for _, l := range lines {
			if !l.active || l.kind != "product" || l.stock == nil {
				return map[string]any{"placed": false, "reason": "item_unavailable", "item_id": l.itemID, "name": l.name, "message": "یکی از اقلام سبد خرید دیگر در دسترس نیست."}, nil
			}
			if *l.stock < l.quantity {
				return map[string]any{
					"placed": false, "reason": "insufficient_stock", "item_id": l.itemID, "name": l.name,
					"available_stock": *l.stock, "requested_quantity": l.quantity,
					"message": "موجودی یکی از اقلام سبد خرید کافی نیست.",
				}, nil
			}
			if l.requiresShipping {
				needsShipping = true
			}
			subtotal += l.price * int64(l.quantity)
		}
		// Physical goods need somewhere to go: refuse the order until the
		// conversation has a recipient name, phone and address.
		if needsShipping {
			missing := deliveryMissing(deliveryName, deliveryPhone, deliveryAddress)
			if len(missing) > 0 {
				return map[string]any{
					"placed": false, "reason": "missing_delivery_info", "missing": missing,
					"message": "برای ارسال سفارش، نام گیرنده، شماره تماس و آدرس لازم است.",
				}, nil
			}
		}
		disc, err := getApprovedDiscount(ctx, tx, c.Bid, c.Cid, true)
		if err != nil {
			return nil, err
		}
		discountPercent := 0
		var discountToman int64
		var discountRequestID any
		if disc.Found {
			discountPercent = disc.Percent
			discountToman = subtotal * int64(disc.Percent) / 100
			discountRequestID = disc.ID
		}
		total := subtotal - discountToman
		orderID := uuid.NewString()
		status := "pending_payment"
		var paidAt any
		var expiresAt *time.Time
		if total == 0 {
			status = "paid"
			paidAt = s.now()
		} else {
			exp := s.now().Add(s.cfg.PaymentTTL)
			expiresAt = &exp
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO orders(id,business_id,conversation_id,contact_id,cart_id,status,subtotal_toman,discount_percent,discount_toman,total_toman,discount_request_id,paid_at,expires_at,recipient_name,recipient_phone,shipping_city,shipping_address)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
			orderID, c.Bid, c.Cid, contactID, cartID, status, subtotal, discountPercent, discountToman, total, discountRequestID, paidAt,
			expiresAt, deliveryName, deliveryPhone, deliveryCity, deliveryAddress); err != nil {
			return nil, err
		}
		items := make([]orderItemView, 0, len(lines))
		for _, l := range lines {
			lineTotal := l.price * int64(l.quantity)
			if _, err := tx.Exec(ctx, `
				INSERT INTO order_items(id,business_id,order_id,catalog_item_id,name,quantity,unit_price_toman,line_total_toman)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
				uuid.NewString(), c.Bid, orderID, l.itemID, l.name, l.quantity, l.price, lineTotal); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE catalog_items SET stock=stock-$1, updated_at=now() WHERE id=$2 AND business_id=$3`, l.quantity, l.itemID, c.Bid); err != nil {
				return nil, err
			}
			items = append(items, orderItemView{
				ItemID: l.itemID, Name: l.name, Quantity: l.quantity, UnitPriceToman: l.price, UnitPriceLabel: jalali.FormatToman(l.price),
				LineTotalToman: lineTotal, LineTotalLabel: jalali.FormatToman(lineTotal),
			})
		}
		if _, err := tx.Exec(ctx, `UPDATE carts SET status='converted', updated_at=now() WHERE id=$1 AND business_id=$2`, cartID, c.Bid); err != nil {
			return nil, err
		}
		if disc.Found {
			if _, err := tx.Exec(ctx, `UPDATE discount_requests SET applied_order_id=$1 WHERE id=$2 AND business_id=$3`, orderID, disc.ID, c.Bid); err != nil {
				return nil, err
			}
		}
		stage := "order_placed"
		if status == "paid" {
			stage = "paid"
		}
		if _, err := tx.Exec(ctx, `UPDATE conversations SET stage=$1, last_message_at=now() WHERE id=$2 AND business_id=$3`, stage, c.Cid, c.Bid); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		view := orderView{
			OrderID: orderID, Status: status, SubtotalToman: subtotal, SubtotalLabel: jalali.FormatToman(subtotal),
			DiscountPercent: discountPercent, DiscountToman: discountToman, DiscountLabel: jalali.FormatToman(discountToman),
			TotalToman: total, TotalLabel: jalali.FormatToman(total), Items: items, PaymentRequired: status == "pending_payment", Paid: status == "paid",
			ExpiresAt: expiresAt, RecipientName: deliveryName, RecipientPhone: deliveryPhone, ShippingCity: deliveryCity, ShippingAddress: deliveryAddress,
		}
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "order_placed", "", map[string]any{"order_id": orderID, "total_toman": total, "discount_percent": discountPercent})
		itemsSummary := make([]string, 0, len(items))
		for _, it := range items {
			itemsSummary = append(itemsSummary, fmt.Sprintf("%s × %d", it.Name, it.Quantity))
		}
		note := fmt.Sprintf("مشتری: %s\nمبلغ: %s\nاقلام: %s", s.convContactName(ctx, c.Bid, c.Cid), jalali.FormatToman(total), strings.Join(itemsSummary, "، "))
		if deliveryName != "" {
			note += fmt.Sprintf("\nگیرنده: %s — %s\nآدرس: %s", deliveryName, deliveryPhone, deliveryAddress)
		}
		s.notifyOwner(ctx, c.Bid, "order_placed", "order_placed:"+orderID, "سفارش جدید ثبت شد", note, s.panelConvURL(c.Cid))
		msg := "سفارش ثبت شد و در انتظار پرداخت است."
		if status == "paid" {
			msg = "سفارش ثبت و پرداخت شد."
		}
		return map[string]any{"placed": true, "order": view, "message": msg}, nil
	})
	s.writeToolResult(w, r.Context(), c, "place_order", req, data, cached, start, err)
}

func (s *Server) toolCreatePaymentLink(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		OrderID string `json:"order_id"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	// The tool spec promises: "If order_id is omitted, the latest pending order
	// of this conversation is used." Resolve a blank/omitted id here so a
	// model that omits it (or sends "") never gets a bad_request failure.
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" {
		err := s.pool.QueryRow(r.Context(), `SELECT id FROM orders WHERE business_id=$1 AND conversation_id=$2 AND status='pending_payment' ORDER BY created_at DESC LIMIT 1`, c.Bid, c.Cid).Scan(&orderID)
		if dbNotFound(err) {
			empty := map[string]any{"created": false, "reason": "no_pending_order", "message": "سفارش در انتظار پرداختی برای این گفتگو وجود ندارد."}
			s.writeToolResult(w, r.Context(), c, "create_payment_link", req, empty, false, start, nil)
			return
		}
		if err != nil {
			s.writeToolResult(w, r.Context(), c, "create_payment_link", req, nil, false, start, err)
			return
		}
	}
	data, cached, err := s.idempotent(r.Context(), c, "create_payment_link", req, func() (any, error) {
		if _, err := uuid.Parse(orderID); err != nil {
			return nil, terr(http.StatusBadRequest, "bad_request", "شناسه سفارش نامعتبر است")
		}
		ctx := r.Context()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		var status string
		var total int64
		var expiresAt *time.Time
		err = tx.QueryRow(ctx, `SELECT status,total_toman,expires_at FROM orders WHERE id=$1 AND business_id=$2 FOR UPDATE`, orderID, c.Bid).Scan(&status, &total, &expiresAt)
		if dbNotFound(err) {
			return nil, terr(http.StatusNotFound, "order_not_found", "این سفارش در فروشگاه شما وجود ندارد")
		}
		if err != nil {
			return nil, err
		}
		if status == "paid" || status == "fulfilled" {
			return map[string]any{"created": false, "already_paid": true, "order_id": orderID, "status": status, "message": "این سفارش قبلاً پرداخت شده است."}, nil
		}
		if status == "cancelled" {
			return map[string]any{"created": false, "reason": "order_cancelled", "order_id": orderID, "message": "این سفارش لغو شده است."}, nil
		}
		if expiresAt != nil && expiresAt.Before(s.now()) {
			return map[string]any{
				"created": false, "reason": "order_expired", "order_id": orderID,
				"message": "مهلت پرداخت این سفارش به پایان رسیده است؛ لطفاً سفارش را دوباره ثبت کنید.",
			}, nil
		}
		var existingID, existingURL string
		var existingAmount int64
		var existingTest bool
		err = tx.QueryRow(ctx, `SELECT id,payment_url,amount_toman,test_mode FROM payments WHERE order_id=$1 AND business_id=$2 AND status='pending' LIMIT 1`, orderID, c.Bid).Scan(&existingID, &existingURL, &existingAmount, &existingTest)
		if err == nil {
			return map[string]any{
				"created": false, "existing": true, "payment_id": existingID, "order_id": orderID,
				"amount_toman": existingAmount, "amount_label": jalali.FormatToman(existingAmount),
				"payment_url": existingURL, "provider": s.pay.Name(), "test_mode": existingTest, "status": "pending",
				"message": "لینک پرداخت قبلاً برای این سفارش ساخته شده است.",
			}, nil
		}
		if !dbNotFound(err) {
			return nil, err
		}
		paymentID := uuid.NewString()
		token := uuid.NewString() + uuid.NewString()
		callback := s.cfg.PaymentPublicBase() + "/api/payments/zarinpal/callback?payment_id=" + paymentID + "&token=" + token
		res, err := s.pay.Create(ctx, payments.CreateRequest{PaymentID: paymentID, Token: token, AmountToman: total, Description: "پرداخت سفارش فروشگاهی", CallbackURL: callback})
		if err != nil {
			s.log.Error("payment provider create failed", "error", err.Error(), "business_id", c.Bid)
			return nil, terr(http.StatusBadGateway, "payment_provider_error", "اتصال به درگاه پرداخت ناموفق بود")
		}
		url := res.PaymentURL
		testMode := s.pay.Name() == "test"
		if testMode {
			url = s.cfg.PublicBaseURL + "/pay/" + paymentID + "?token=" + token
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments(id,business_id,order_id,provider,amount_toman,status,authority,payment_token,payment_url,test_mode)
			VALUES($1,$2,$3,$4,$5,'pending',$6,$7,$8,$9)`,
			paymentID, c.Bid, orderID, s.pay.Name(), total, res.Authority, token, url, testMode); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "payment_link_created", "", map[string]any{"payment_id": paymentID, "order_id": orderID, "amount_toman": total, "provider": s.pay.Name()})
		return map[string]any{
			"created": true, "payment_id": paymentID, "order_id": orderID,
			"amount_toman": total, "amount_label": jalali.FormatToman(total),
			"payment_url": url, "provider": s.pay.Name(), "test_mode": testMode, "status": "pending",
			"message": "لینک پرداخت آماده است.",
		}, nil
	})
	s.writeToolResult(w, r.Context(), c, "create_payment_link", req, data, cached, start, err)
}

func (s *Server) toolAvailabilityCheck(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		ServiceID string `json:"service_id"`
		Date      string `json:"date"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, err := func() (any, error) {
		if _, err := uuid.Parse(req.ServiceID); err != nil {
			return nil, terr(http.StatusBadRequest, "bad_request", "شناسه خدمت نامعتبر است")
		}
		ctx := r.Context()
		var name string
		var price int64
		var duration *int
		err := s.pool.QueryRow(ctx, `SELECT name,price_toman,duration_minutes FROM catalog_items WHERE id=$1 AND business_id=$2 AND active=true AND kind='service'`, req.ServiceID, c.Bid).Scan(&name, &price, &duration)
		if dbNotFound(err) {
			return nil, terr(http.StatusNotFound, "service_not_found", "این خدمت در کاتالوگ فعال فروشگاه وجود ندارد")
		}
		if err != nil {
			return nil, err
		}
		if duration == nil {
			return nil, errors.New("service has no duration")
		}
		now := s.now()
		date, err := ParseRequestedDate(req.Date, now)
		if err != nil {
			return nil, terr(http.StatusBadRequest, "invalid_date", err.Error())
		}
		st, err := s.loadSettings(ctx, c.Bid)
		if err != nil {
			return nil, err
		}
		wh, err := ParseWorkingHours(st.WorkingHours)
		if err != nil {
			return nil, err
		}
		day := wh[DayKey(date.Weekday())]
		rows, err := s.pool.Query(ctx, `
			SELECT starts_at, ends_at FROM appointments
			WHERE business_id=$1 AND status='booked' AND starts_at >= $2 AND starts_at < $3`,
			c.Bid, date, date.AddDate(0, 0, 1))
		if err != nil {
			return nil, err
		}
		var booked []BookedRange
		for rows.Next() {
			var b BookedRange
			if err := rows.Scan(&b.Start, &b.End); err != nil {
				rows.Close()
				return nil, err
			}
			booked = append(booked, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		allSlots := GenerateSlots(now, date, day, *duration, booked)
		slots := make([]map[string]any, 0, len(allSlots))
		for i, sl := range allSlots {
			if i >= 12 {
				break
			}
			slots = append(slots, map[string]any{
				"start_iso":    sl.Start.Format(time.RFC3339),
				"end_iso":      sl.End.Format(time.RFC3339),
				"time_label":   jalali.ToPersianDigits(sl.Start.In(jalali.Tehran()).Format("15:04")),
				"jalali_label": jalali.FormatDateTime(sl.Start),
			})
		}
		closed := day == nil
		var hours any
		if day != nil {
			hours = map[string]string{"open": day.Open, "close": day.Close}
		}
		msg := ""
		if closed {
			msg = "در این روز تعطیل هستیم."
		} else if len(slots) == 0 {
			msg = "برای این روز زمان آزادی باقی نمانده است."
		}
		return map[string]any{
			"service_id": req.ServiceID, "service_name": name, "duration_minutes": *duration,
			"price_toman": price, "price_label": jalali.FormatToman(price),
			"date_iso": date.Format("2006-01-02"), "date_jalali": jalali.FormatNumeric(date),
			"date_label": jalali.FormatDate(date), "weekday": jalali.WeekdayName(date),
			"closed": closed, "working_hours": hours, "slots": slots, "available_count": len(allSlots), "message": msg,
		}, nil
	}()
	s.writeToolResult(w, r.Context(), c, "check_availability", req, data, false, start, err)
}

func (s *Server) toolBookAppointment(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		ServiceID string `json:"service_id"`
		StartISO  string `json:"start_iso"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	startTime := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "book_appointment", req, func() (any, error) {
		if _, err := uuid.Parse(req.ServiceID); err != nil {
			return nil, terr(http.StatusBadRequest, "bad_request", "شناسه خدمت نامعتبر است")
		}
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.StartISO))
		if err != nil {
			return nil, terr(http.StatusBadRequest, "invalid_start", "زمان شروع باید به قالب ISO 8601 باشد")
		}
		now := s.now()
		start := parsed.In(jalali.Tehran())
		if start.Before(now.Add(30 * time.Minute)) {
			return map[string]any{"booked": false, "reason": "slot_in_past", "message": "این زمان گذشته یا کمتر از ۳۰ دقیقه دیگر است."}, nil
		}
		ctx := r.Context()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, c.Bid); err != nil {
			return nil, err
		}
		var name string
		var price int64
		var duration *int
		err = tx.QueryRow(ctx, `SELECT name,price_toman,duration_minutes FROM catalog_items WHERE id=$1 AND business_id=$2 AND active=true AND kind='service'`, req.ServiceID, c.Bid).Scan(&name, &price, &duration)
		if dbNotFound(err) {
			return nil, terr(http.StatusNotFound, "service_not_found", "این خدمت در کاتالوگ فعال فروشگاه وجود ندارد")
		}
		if err != nil {
			return nil, err
		}
		if duration == nil {
			return nil, errors.New("service has no duration")
		}
		st, err := s.loadSettings(ctx, c.Bid)
		if err != nil {
			return nil, err
		}
		wh, err := ParseWorkingHours(st.WorkingHours)
		if err != nil {
			return nil, err
		}
		day := wh[DayKey(start.Weekday())]
		if !WithinWorkingHours(start, *duration, day) {
			return map[string]any{"booked": false, "reason": "outside_working_hours", "message": "این زمان خارج از ساعات کاری فروشگاه است."}, nil
		}
		end := start.Add(time.Duration(*duration) * time.Minute)
		var conflict bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM appointments WHERE business_id=$1 AND status='booked' AND starts_at < $3 AND ends_at > $2)`,
			c.Bid, start, end).Scan(&conflict); err != nil {
			return nil, err
		}
		if conflict {
			return map[string]any{"booked": false, "reason": "slot_unavailable", "message": "این زمان آزاد نیست؛ لطفاً زمان دیگری را بررسی کنید."}, nil
		}
		var contactID string
		if err := tx.QueryRow(ctx, `SELECT contact_id FROM conversations WHERE id=$1 AND business_id=$2`, c.Cid, c.Bid).Scan(&contactID); err != nil {
			if dbNotFound(err) {
				return nil, terr(http.StatusNotFound, "conversation_not_found", "گفتگو یافت نشد")
			}
			return nil, err
		}
		apptID := uuid.NewString()
		if _, err := tx.Exec(ctx, `
			INSERT INTO appointments(id,business_id,conversation_id,contact_id,service_id,starts_at,ends_at)
			VALUES($1,$2,$3,$4,$5,$6,$7)`, apptID, c.Bid, c.Cid, contactID, req.ServiceID, start, end); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE conversations SET stage='order_placed', last_message_at=now() WHERE id=$1 AND business_id=$2`, c.Cid, c.Bid); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "appointment_booked", "", map[string]any{"appointment_id": apptID, "service_id": req.ServiceID, "starts_at": start.Format(time.RFC3339)})
		s.notifyOwner(ctx, c.Bid, "appointment_booked", "appointment_booked:"+apptID, "نوبت جدید ثبت شد",
			fmt.Sprintf("مشتری: %s\nخدمت: %s\nزمان: %s\nهزینه: %s", s.contactName(ctx, c.Bid, contactID), name, jalali.FormatDateTime(start), jalali.FormatToman(price)),
			s.panelConvURL(c.Cid))
		return map[string]any{
			"booked": true, "appointment_id": apptID, "service_id": req.ServiceID, "service_name": name,
			"start_iso": start.Format(time.RFC3339), "end_iso": end.Format(time.RFC3339),
			"jalali_label": jalali.FormatDateTime(start), "time_label": jalali.ToPersianDigits(start.Format("15:04")),
			"price_toman": price, "price_label": jalali.FormatToman(price),
			"message": "نوبت شما با موفقیت ثبت شد.",
		}, nil
	})
	s.writeToolResult(w, r.Context(), c, "book_appointment", req, data, cached, startTime, err)
}

func (s *Server) toolRequestDiscount(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		Percent int    `json:"percent"`
		Reason  string `json:"reason"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "request_discount", req, func() (any, error) {
		if req.Percent < 1 || req.Percent > 100 {
			return nil, terr(http.StatusBadRequest, "bad_request", "درصد تخفیف باید بین ۱ تا ۱۰۰ باشد")
		}
		req.Reason = strings.TrimSpace(req.Reason)
		if len([]rune(req.Reason)) > 500 {
			req.Reason = string([]rune(req.Reason)[:500])
		}
		ctx := r.Context()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		var capPercent int
		if err := tx.QueryRow(ctx, `SELECT discount_cap_percent FROM agent_settings WHERE business_id=$1`, c.Bid).Scan(&capPercent); err != nil {
			return nil, err
		}
		now := s.now()
		if req.Percent <= capPercent {
			id := uuid.NewString()
			safe := fmt.Sprintf("تخفیف %s٪ برای این خرید تأیید شد.", jalali.ToPersianDigits(strconv.Itoa(req.Percent)))
			if _, err := tx.Exec(ctx, `
				INSERT INTO discount_requests(id,business_id,conversation_id,run_id,requested_percent,reason,status,customer_safe_message,decided_at)
				VALUES($1,$2,$3,$4,$5,$6,'approved',$7,$8)`, id, c.Bid, c.Cid, c.Rid, req.Percent, req.Reason, safe, now); err != nil {
				return nil, err
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, err
			}
			s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "discount_auto_approved", "", map[string]any{"request_id": id, "percent": req.Percent, "cap": capPercent})
			return map[string]any{
				"status": "approved", "approved": true, "within_cap": true, "percent": req.Percent,
				"request_id": id, "customer_safe_message": safe,
			}, nil
		}
		var existingID string
		err = tx.QueryRow(ctx, `SELECT id FROM discount_requests WHERE business_id=$1 AND conversation_id=$2 AND status='pending' ORDER BY created_at DESC LIMIT 1`, c.Bid, c.Cid).Scan(&existingID)
		if err == nil {
			s.notifyOwner(ctx, c.Bid, "pending_discount", "pending_discount:"+existingID, "درخواست تخفیف در انتظار تأیید",
				fmt.Sprintf("مشتری: %s\nدرصد درخواستی: %s٪\nدلیل: %s", s.convContactName(ctx, c.Bid, c.Cid), jalali.ToPersianDigits(strconv.Itoa(req.Percent)), req.Reason),
				s.panelConvURL(c.Cid))
			return map[string]any{
				"status": "pending_approval", "approved": false, "request_id": existingID,
				"customer_safe_message": "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.",
			}, nil
		}
		if !dbNotFound(err) {
			return nil, err
		}
		id := uuid.NewString()
		if _, err := tx.Exec(ctx, `
			INSERT INTO discount_requests(id,business_id,conversation_id,run_id,requested_percent,reason,status,customer_safe_message)
			VALUES($1,$2,$3,$4,$5,$6,'pending',$7)`, id, c.Bid, c.Cid, c.Rid, req.Percent, req.Reason, "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم."); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "discount_requested", "", map[string]any{"request_id": id, "percent": req.Percent, "cap": capPercent})
		s.notifyOwner(ctx, c.Bid, "pending_discount", "pending_discount:"+id, "درخواست تخفیف در انتظار تأیید",
			fmt.Sprintf("مشتری: %s\nدرصد درخواستی: %s٪\nدلیل: %s", s.convContactName(ctx, c.Bid, c.Cid), jalali.ToPersianDigits(strconv.Itoa(req.Percent)), req.Reason),
			s.panelConvURL(c.Cid))
		return map[string]any{
			"status": "pending_approval", "approved": false, "request_id": id,
			"customer_safe_message": "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.",
		}, nil
	})
	s.writeToolResult(w, r.Context(), c, "request_discount", req, data, cached, start, err)
}

func (s *Server) toolHandoff(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		Reason  string `json:"reason"`
		Summary string `json:"summary"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "handoff_to_human", req, func() (any, error) {
		req.Reason = strings.TrimSpace(req.Reason)
		req.Summary = strings.TrimSpace(req.Summary)
		if len([]rune(req.Reason)) > 500 {
			req.Reason = string([]rune(req.Reason)[:500])
		}
		if len([]rune(req.Summary)) > 4000 {
			req.Summary = string([]rune(req.Summary)[:4000])
		}
		ctx := r.Context()
		var summary, status string
		err := s.pool.QueryRow(ctx, `
			UPDATE conversations SET status='human', summary=CASE WHEN $3 <> '' THEN $3 ELSE summary END
			WHERE id=$1 AND business_id=$2 RETURNING summary,status`, c.Cid, c.Bid, req.Summary).Scan(&summary, &status)
		if dbNotFound(err) {
			return nil, terr(http.StatusNotFound, "conversation_not_found", "گفتگو یافت نشد")
		}
		if err != nil {
			return nil, err
		}
		if summary == "" {
			summary = "گفتگو برای بررسی همکار انسانی ارجاع شد."
		}
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "handoff", "", map[string]any{"reason": req.Reason, "summary": summary})
		s.notifyOwner(ctx, c.Bid, "handoff", "handoff:"+c.Cid+":"+c.Rid, "گفتگو به انسان ارجاع شد",
			fmt.Sprintf("مشتری: %s\nدلیل: %s\nخلاصه: %s", s.convContactName(ctx, c.Bid, c.Cid), req.Reason, summary),
			s.panelConvURL(c.Cid))
		return map[string]any{"handoff": true, "status": status, "summary": summary, "message": "گفتگو به همکار انسانی سپرده شد."}, nil
	})
	s.writeToolResult(w, r.Context(), c, "handoff_to_human", req, data, cached, start, err)
}
