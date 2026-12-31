package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/foroushyar/foroushyar/core/internal/cryptoutil"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

type contactDTO struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Username   string `json:"username"`
	ExternalID string `json:"external_id"`
}

type channelRefDTO struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
}

type conversationListItem struct {
	ID               string        `json:"id"`
	Status           string        `json:"status"`
	Stage            string        `json:"stage"`
	Summary          string        `json:"summary"`
	LastMessageAt    time.Time     `json:"last_message_at"`
	CreatedAt        time.Time     `json:"created_at"`
	Contact          contactDTO    `json:"contact"`
	Channel          channelRefDTO `json:"channel"`
	LastMessage      string        `json:"last_message"`
	LastSender       string        `json:"last_sender"`
	PendingDiscounts int           `json:"pending_discounts"`
}

type messageDTO struct {
	ID             string          `json:"id"`
	Seq            int64           `json:"seq"`
	Direction      string          `json:"direction"`
	Sender         string          `json:"sender"`
	Content        string          `json:"content"`
	Kind           string          `json:"kind"`
	DeliveryStatus string          `json:"delivery_status"`
	Meta           json.RawMessage `json:"meta"`
	CreatedAt      time.Time       `json:"created_at"`
}

type discountDTO struct {
	ID                  string     `json:"id"`
	ConversationID      string     `json:"conversation_id"`
	ContactName         string     `json:"contact_name,omitempty"`
	RequestedPercent    int        `json:"requested_percent"`
	Reason              string     `json:"reason"`
	Status              string     `json:"status"`
	CustomerSafeMessage string     `json:"customer_safe_message"`
	CreatedAt           time.Time  `json:"created_at"`
	DecidedAt           *time.Time `json:"decided_at"`
	DecidedBy           *string    `json:"decided_by_name,omitempty"`
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	status := r.URL.Query().Get("status")
	stage := r.URL.Query().Get("stage")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	where := []string{"c.business_id=$1"}
	args := []any{id.BusinessID}
	next := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if q != "" {
		p := next("%" + q + "%")
		where = append(where, fmt.Sprintf("(ct.name ILIKE %s OR ct.username ILIKE %s OR ct.external_id ILIKE %s OR c.summary ILIKE %s)", p, p, p, p))
	}
	switch status {
	case "bot", "human", "closed":
		where = append(where, "c.status="+next(status))
	}
	switch stage {
	case "new", "negotiating", "order_placed", "paid", "lost":
		where = append(where, "c.stage="+next(stage))
	}
	limitParam := next(limit)
	query := `
		SELECT c.id, c.status, c.stage, c.summary, c.last_message_at, c.created_at,
		       ct.id, ct.name, ct.username, ct.external_id,
		       ch.id, ch.type, ch.name,
		       COALESCE((SELECT m.content FROM messages m WHERE m.conversation_id=c.id AND m.business_id=c.business_id ORDER BY m.seq DESC LIMIT 1), ''),
		       COALESCE((SELECT m.sender FROM messages m WHERE m.conversation_id=c.id AND m.business_id=c.business_id ORDER BY m.seq DESC LIMIT 1), ''),
		       (SELECT count(*) FROM discount_requests d WHERE d.business_id=c.business_id AND d.conversation_id=c.id AND d.status='pending')
		FROM conversations c
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		JOIN channels ch ON ch.id=c.channel_id AND ch.business_id=c.business_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY c.last_message_at DESC
		LIMIT ` + limitParam
	rows, err := s.pool.Query(r.Context(), query, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت گفتگوها")
		return
	}
	defer rows.Close()
	out := []conversationListItem{}
	for rows.Next() {
		var it conversationListItem
		if err := rows.Scan(&it.ID, &it.Status, &it.Stage, &it.Summary, &it.LastMessageAt, &it.CreatedAt,
			&it.Contact.ID, &it.Contact.Name, &it.Contact.Username, &it.Contact.ExternalID,
			&it.Channel.ID, &it.Channel.Type, &it.Channel.Name, &it.LastMessage, &it.LastSender, &it.PendingDiscounts); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن گفتگوها")
			return
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": out, "count": len(out)})
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	convID := urlParam(r, "id")
	if _, err := uuid.Parse(convID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه گفتگو نامعتبر است")
		return
	}
	var item conversationListItem
	err := s.pool.QueryRow(r.Context(), `
		SELECT c.id, c.status, c.stage, c.summary, c.last_message_at, c.created_at,
		       ct.id, ct.name, ct.username, ct.external_id,
		       ch.id, ch.type, ch.name,
		       COALESCE((SELECT m.content FROM messages m WHERE m.conversation_id=c.id AND m.business_id=c.business_id ORDER BY m.seq DESC LIMIT 1), ''),
		       COALESCE((SELECT m.sender FROM messages m WHERE m.conversation_id=c.id AND m.business_id=c.business_id ORDER BY m.seq DESC LIMIT 1), ''),
		       (SELECT count(*) FROM discount_requests d WHERE d.business_id=c.business_id AND d.conversation_id=c.id AND d.status='pending')
		FROM conversations c
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		JOIN channels ch ON ch.id=c.channel_id AND ch.business_id=c.business_id
		WHERE c.id=$1 AND c.business_id=$2`, convID, id.BusinessID).Scan(
		&item.ID, &item.Status, &item.Stage, &item.Summary, &item.LastMessageAt, &item.CreatedAt,
		&item.Contact.ID, &item.Contact.Name, &item.Contact.Username, &item.Contact.ExternalID,
		&item.Channel.ID, &item.Channel.Type, &item.Channel.Name, &item.LastMessage, &item.LastSender, &item.PendingDiscounts)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "گفتگو یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت گفتگو")
		return
	}

	msgRows, err := s.pool.Query(r.Context(), `
		SELECT id, seq, direction, sender, content, kind, delivery_status, meta, created_at FROM (
			SELECT id, seq, direction, sender, content, kind, delivery_status, meta, created_at
			FROM messages WHERE conversation_id=$1 AND business_id=$2 ORDER BY seq DESC LIMIT 100
		) recent ORDER BY seq ASC`, convID, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت پیام‌ها")
		return
	}
	messages := []messageDTO{}
	for msgRows.Next() {
		var m messageDTO
		if err := msgRows.Scan(&m.ID, &m.Seq, &m.Direction, &m.Sender, &m.Content, &m.Kind, &m.DeliveryStatus, &m.Meta, &m.CreatedAt); err != nil {
			msgRows.Close()
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن پیام‌ها")
			return
		}
		messages = append(messages, m)
	}
	msgRows.Close()

	discRows, err := s.pool.Query(r.Context(), `
		SELECT d.id, d.conversation_id, d.requested_percent, d.reason, d.status, d.customer_safe_message, d.created_at, d.decided_at, u.name
		FROM discount_requests d LEFT JOIN users u ON u.id=d.decided_by AND u.business_id=d.business_id
		WHERE d.conversation_id=$1 AND d.business_id=$2 ORDER BY d.created_at DESC LIMIT 20`, convID, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت درخواست‌های تخفیف")
		return
	}
	discounts := []discountDTO{}
	for discRows.Next() {
		var d discountDTO
		if err := discRows.Scan(&d.ID, &d.ConversationID, &d.RequestedPercent, &d.Reason, &d.Status, &d.CustomerSafeMessage, &d.CreatedAt, &d.DecidedAt, &d.DecidedBy); err != nil {
			discRows.Close()
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن درخواست‌ها")
			return
		}
		discounts = append(discounts, d)
	}
	discRows.Close()

	runRows, err := s.pool.Query(r.Context(), `
		SELECT id, status, provider, model, error, attempts, started_at, finished_at
		FROM agent_runs WHERE conversation_id=$1 AND business_id=$2 ORDER BY started_at DESC LIMIT 8`, convID, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت اجراهای عامل")
		return
	}
	runs := []map[string]any{}
	for runRows.Next() {
		var rid, status, provider, model, errText string
		var attempts int
		var startedAt time.Time
		var finishedAt *time.Time
		if err := runRows.Scan(&rid, &status, &provider, &model, &errText, &attempts, &startedAt, &finishedAt); err != nil {
			runRows.Close()
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن اجراها")
			return
		}
		runs = append(runs, map[string]any{"id": rid, "status": status, "provider": provider, "model": model, "error": errText, "attempts": attempts, "started_at": startedAt, "finished_at": finishedAt})
	}
	runRows.Close()

	cart, _ := s.buildCartView(r.Context(), s.pool, id.BusinessID, convID)
	orders, err := s.listOrders(r.Context(), id.BusinessID, orderFilter{ConversationID: convID, Limit: 20})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت سفارش‌ها")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversation": item, "messages": messages, "discount_requests": discounts, "runs": runs, "cart": cart, "orders": orders})
}

func (s *Server) sendToChannel(ctx context.Context, channelType, encCreds, externalID, text string) (string, error) {
	creds := encCreds
	if channelType == "telegram" {
		if creds == "" {
			return "", errors.New("channel has no credentials")
		}
		plain, err := cryptoutil.Decrypt(s.cfg.CredentialsKey, creds)
		if err != nil {
			return "", fmt.Errorf("decrypt channel credentials: %w", err)
		}
		creds = plain
	}
	return s.channels.Send(ctx, channelType, creds, externalID, text)
}

type channelTarget struct {
	Type       string
	ExternalID string
	EncCreds   string
	Status     string
}

func (s *Server) loadChannelTarget(ctx context.Context, q dbQuerier, businessID, conversationID string) (channelTarget, error) {
	var t channelTarget
	err := q.QueryRow(ctx, `
		SELECT ch.type, ct.external_id, ch.credentials, ch.status
		FROM conversations c
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		JOIN channels ch ON ch.id=c.channel_id AND ch.business_id=c.business_id
		WHERE c.id=$1 AND c.business_id=$2`, conversationID, businessID).Scan(&t.Type, &t.ExternalID, &t.EncCreds, &t.Status)
	return t, err
}

func (s *Server) deliverStoredMessage(ctx context.Context, businessID, messageID string) error {
	var convID, content, deliveryStatus string
	if err := s.pool.QueryRow(ctx, `SELECT conversation_id,content,delivery_status FROM messages WHERE id=$1 AND business_id=$2`, messageID, businessID).Scan(&convID, &content, &deliveryStatus); err != nil {
		return err
	}
	if deliveryStatus == "sent" {
		return nil
	}
	target, err := s.loadChannelTarget(ctx, s.pool, businessID, convID)
	if err != nil {
		return err
	}
	if target.Status != "active" {
		_, _ = s.pool.Exec(ctx, `UPDATE messages SET delivery_status='failed' WHERE id=$1 AND business_id=$2`, messageID, businessID)
		return errors.New("channel is disabled")
	}
	if _, err := s.sendToChannel(ctx, target.Type, target.EncCreds, target.ExternalID, content); err != nil {
		_, _ = s.pool.Exec(ctx, `UPDATE messages SET delivery_status='failed' WHERE id=$1 AND business_id=$2`, messageID, businessID)
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE messages SET delivery_status='sent' WHERE id=$1 AND business_id=$2`, messageID, businessID)
	return err
}

func (s *Server) handleHumanReply(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	convID := urlParam(r, "id")
	if _, err := uuid.Parse(convID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه گفتگو نامعتبر است")
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if n := len([]rune(req.Text)); n < 1 || n > 4000 {
		writeErr(w, http.StatusBadRequest, "invalid_text", "متن پیام باید بین ۱ تا ۴۰۰۰ کاراکتر باشد")
		return
	}
	ctx := r.Context()
	target, err := s.loadChannelTarget(ctx, s.pool, id.BusinessID, convID)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "گفتگو یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت اطلاعات کانال")
		return
	}
	if target.Status != "active" {
		writeErr(w, http.StatusConflict, "channel_disabled", "این کانال غیرفعال است")
		return
	}
	msgID := uuid.NewString()
	var createdAt time.Time
	err = s.pool.QueryRow(ctx, `
		INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,delivery_status)
		VALUES($1,$2,$3,'outbound','human',$4,'text','pending') RETURNING created_at`,
		msgID, id.BusinessID, convID, req.Text).Scan(&createdAt)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ذخیره پیام")
		return
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE conversations SET status='human', stage=CASE WHEN stage='new' THEN 'negotiating' ELSE stage END, last_message_at=now()
		WHERE id=$1 AND business_id=$2`, convID, id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در به‌روزرسانی گفتگو")
		return
	}
	deliveryErr := ""
	status := "sent"
	if _, err := s.sendToChannel(ctx, target.Type, target.EncCreds, target.ExternalID, req.Text); err != nil {
		status = "failed"
		deliveryErr = err.Error()
	}
	if _, err := s.pool.Exec(ctx, `UPDATE messages SET delivery_status=$3 WHERE id=$1 AND business_id=$2`, msgID, id.BusinessID, status); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در به‌روزرسانی وضعیت پیام")
		return
	}
	resp := map[string]any{
		"id": msgID, "seq": 0, "direction": "outbound", "sender": "human", "content": req.Text, "kind": "text",
		"delivery_status": status, "meta": map[string]any{}, "created_at": createdAt,
	}
	if deliveryErr != "" {
		resp["delivery_error"] = "ارسال به کانال ناموفق بود؛ پیام در صندوق ذخیره شد."
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	convID := urlParam(r, "id")
	if _, err := uuid.Parse(convID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه گفتگو نامعتبر است")
		return
	}
	var req struct {
		Stage  *string `json:"stage"`
		Status *string `json:"status"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	if req.Stage == nil && req.Status == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "حداقل یک فیلد stage یا status لازم است")
		return
	}
	if req.Stage != nil {
		switch *req.Stage {
		case "new", "negotiating", "order_placed", "paid", "lost":
		default:
			writeErr(w, http.StatusBadRequest, "invalid_stage", "مرحله فروش نامعتبر است")
			return
		}
	}
	if req.Status != nil {
		switch *req.Status {
		case "bot", "human", "closed":
		default:
			writeErr(w, http.StatusBadRequest, "invalid_status", "وضعیت گفتگو نامعتبر است")
			return
		}
	}
	var stage, status, summary string
	err := s.pool.QueryRow(r.Context(), `
		UPDATE conversations SET stage=COALESCE($3,stage), status=COALESCE($4,status)
		WHERE id=$1 AND business_id=$2 RETURNING stage,status,summary`, convID, id.BusinessID, req.Stage, req.Status).Scan(&stage, &status, &summary)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "گفتگو یافت نشد")
		return
	}
	if err != nil {
		if isUniqueViolation(err) {
			writeErr(w, http.StatusConflict, "open_conversation_exists", "برای این مشتری یک گفتگوی باز دیگر وجود دارد")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در به‌روزرسانی گفتگو")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": convID, "stage": stage, "status": status, "summary": summary})
}

func (s *Server) handleMarkConversationRead(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListDiscountRequests(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	status := r.URL.Query().Get("status")
	where := "d.business_id=$1"
	args := []any{id.BusinessID}
	if status == "pending" || status == "approved" || status == "rejected" {
		where += " AND d.status=$2"
		args = append(args, status)
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT d.id, d.conversation_id, ct.name, d.requested_percent, d.reason, d.status, d.customer_safe_message, d.created_at, d.decided_at, u.name
		FROM discount_requests d
		JOIN conversations c ON c.id=d.conversation_id AND c.business_id=d.business_id
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		LEFT JOIN users u ON u.id=d.decided_by AND u.business_id=d.business_id
		WHERE `+where+` ORDER BY d.created_at DESC LIMIT 100`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت درخواست‌های تخفیف")
		return
	}
	defer rows.Close()
	out := []discountDTO{}
	for rows.Next() {
		var d discountDTO
		if err := rows.Scan(&d.ID, &d.ConversationID, &d.ContactName, &d.RequestedPercent, &d.Reason, &d.Status, &d.CustomerSafeMessage, &d.CreatedAt, &d.DecidedAt, &d.DecidedBy); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن درخواست‌ها")
			return
		}
		out = append(out, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": out, "count": len(out)})
}

func (s *Server) handleApproveDiscount(w http.ResponseWriter, r *http.Request) {
	s.decideDiscount(w, r, true)
}
func (s *Server) handleRejectDiscount(w http.ResponseWriter, r *http.Request) {
	s.decideDiscount(w, r, false)
}

func (s *Server) decideDiscount(w http.ResponseWriter, r *http.Request, approve bool) {
	id, _ := identityFrom(r.Context())
	reqID := urlParam(r, "id")
	if _, err := uuid.Parse(reqID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه درخواست نامعتبر است")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)
	var convID, status string
	var percent int
	err = tx.QueryRow(ctx, `SELECT conversation_id,status,requested_percent FROM discount_requests WHERE id=$1 AND business_id=$2 FOR UPDATE`, reqID, id.BusinessID).Scan(&convID, &status, &percent)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "درخواست تخفیف یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت درخواست")
		return
	}
	if status != "pending" {
		writeErr(w, http.StatusConflict, "already_decided", "این درخواست قبلاً بررسی شده است")
		return
	}
	newStatus := "rejected"
	msgText := "متأسفانه درخواست شما تأیید نشد. می‌توانم سفارش را با قیمت اصلی ثبت کنم."
	if approve {
		newStatus = "approved"
		msgText = fmt.Sprintf("مدیر فروشگاه با درخواست شما موافقت کرد: تخفیف %s٪ برای خرید شما فعال شد. 🎉", jalali.ToPersianDigits(strconv.Itoa(percent)))
	}
	if _, err := tx.Exec(ctx, `UPDATE discount_requests SET status=$3, decided_by=$4, decided_at=now() WHERE id=$1 AND business_id=$2`, reqID, id.BusinessID, newStatus, id.UserID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت تصمیم")
		return
	}
	msgID := uuid.NewString()
	idemKey := "discount_decision:" + reqID
	_, err = tx.Exec(ctx, `
		INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,idempotency_key,delivery_status)
		VALUES($1,$2,$3,'outbound','agent',$4,'text',$5,'pending')
		ON CONFLICT (business_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`,
		msgID, id.BusinessID, convID, msgText, idemKey)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد پیام")
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE conversations SET last_message_at=now(), stage=CASE WHEN stage='new' THEN 'negotiating' ELSE stage END
		WHERE id=$1 AND business_id=$2`, convID, id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در به‌روزرسانی گفتگو")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت نهایی")
		return
	}
	// Resolve the actual message id (ON CONFLICT may have kept an earlier row).
	_ = s.pool.QueryRow(ctx, `SELECT id FROM messages WHERE business_id=$1 AND idempotency_key=$2`, id.BusinessID, idemKey).Scan(&msgID)
	s.logEvent(ctx, id.BusinessID, convID, "", "discount_"+newStatus, "", map[string]any{"request_id": reqID, "percent": percent, "decided_by": id.UserID})
	deliveryErr := ""
	if err := s.deliverStoredMessage(ctx, id.BusinessID, msgID); err != nil {
		deliveryErr = "پیام اطلاع‌رسانی ذخیره شد اما ارسال به کانال ناموفق بود."
		s.log.Warn("discount decision message delivery failed", "error", err.Error())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": reqID, "conversation_id": convID, "status": newStatus, "requested_percent": percent,
		"message_id": msgID, "message": msgText, "delivery_warning": deliveryErr,
	})
}

type runListItem struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	ContactName    string     `json:"contact_name"`
	Status         string     `json:"status"`
	Provider       string     `json:"provider"`
	Model          string     `json:"model"`
	Error          string     `json:"error"`
	Attempts       int        `json:"attempts"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	ReplyMessageID *string    `json:"reply_message_id"`
	InboundPreview string     `json:"inbound_preview"`
}

func (s *Server) handleListAgentRuns(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := "ar.business_id=$1"
	args := []any{id.BusinessID}
	if conv := r.URL.Query().Get("conversation_id"); conv != "" {
		if _, err := uuid.Parse(conv); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "شناسه گفتگو نامعتبر است")
			return
		}
		where += " AND ar.conversation_id=$2"
		args = append(args, conv)
	}
	args = append(args, limit)
	rows, err := s.pool.Query(r.Context(), fmt.Sprintf(`
		SELECT ar.id, ar.conversation_id, ct.name, ar.status, ar.provider, ar.model, ar.error, ar.attempts, ar.started_at, ar.finished_at, ar.reply_message_id,
		       LEFT(COALESCE(im.content, ''), 140)
		FROM agent_runs ar
		JOIN conversations c ON c.id=ar.conversation_id AND c.business_id=ar.business_id
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		LEFT JOIN messages im ON im.id=ar.inbound_message_id AND im.business_id=ar.business_id
		WHERE %s ORDER BY ar.started_at DESC LIMIT $%d`, where, len(args)), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت اجراهای عامل")
		return
	}
	defer rows.Close()
	out := []runListItem{}
	for rows.Next() {
		var it runListItem
		if err := rows.Scan(&it.ID, &it.ConversationID, &it.ContactName, &it.Status, &it.Provider, &it.Model, &it.Error, &it.Attempts, &it.StartedAt, &it.FinishedAt, &it.ReplyMessageID, &it.InboundPreview); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن اجراها")
			return
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out, "count": len(out)})
}

func (s *Server) handleGetAgentRun(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	runID := urlParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه اجرا نامعتبر است")
		return
	}
	var run runListItem
	err := s.pool.QueryRow(r.Context(), `
		SELECT ar.id, ar.conversation_id, ct.name, ar.status, ar.provider, ar.model, ar.error, ar.attempts, ar.started_at, ar.finished_at, ar.reply_message_id,
		       LEFT(COALESCE(im.content, ''), 400)
		FROM agent_runs ar
		JOIN conversations c ON c.id=ar.conversation_id AND c.business_id=ar.business_id
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		LEFT JOIN messages im ON im.id=ar.inbound_message_id AND im.business_id=ar.business_id
		WHERE ar.id=$1 AND ar.business_id=$2`, runID, id.BusinessID).Scan(
		&run.ID, &run.ConversationID, &run.ContactName, &run.Status, &run.Provider, &run.Model, &run.Error, &run.Attempts, &run.StartedAt, &run.FinishedAt, &run.ReplyMessageID, &run.InboundPreview)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "اجرای عامل یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت اجرا")
		return
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id, type, tool_name, payload, created_at FROM agent_events WHERE run_id=$1 AND business_id=$2 ORDER BY id`, runID, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت رویدادها")
		return
	}
	defer rows.Close()
	events := []map[string]any{}
	for rows.Next() {
		var eid int64
		var typ, tool string
		var payload json.RawMessage
		var createdAt time.Time
		if err := rows.Scan(&eid, &typ, &tool, &payload, &createdAt); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن رویدادها")
			return
		}
		events = append(events, map[string]any{"id": eid, "type": typ, "tool_name": tool, "payload": payload, "created_at": createdAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "events": events})
}

func (s *Server) handleListAgentLogs(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	where := "e.business_id=$1"
	args := []any{id.BusinessID}
	if conv := r.URL.Query().Get("conversation_id"); conv != "" {
		if _, err := uuid.Parse(conv); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "شناسه گفتگو نامعتبر است")
			return
		}
		args = append(args, conv)
		where += fmt.Sprintf(" AND e.conversation_id=$%d", len(args))
	}
	if typ := r.URL.Query().Get("type"); typ != "" && len(typ) <= 40 {
		args = append(args, typ)
		where += fmt.Sprintf(" AND e.type=$%d", len(args))
	}
	args = append(args, limit)
	rows, err := s.pool.Query(r.Context(), fmt.Sprintf(`
		SELECT e.id, COALESCE(e.conversation_id::text,''), COALESCE(ct.name,''), COALESCE(e.run_id::text,''), e.type, e.tool_name, e.payload, e.created_at
		FROM agent_events e
		LEFT JOIN conversations c ON c.id=e.conversation_id AND c.business_id=e.business_id
		LEFT JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		WHERE %s ORDER BY e.id DESC LIMIT $%d`, where, len(args)), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت لاگ‌ها")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var eid int64
		var convID, contactName, runID, typ, tool string
		var payload json.RawMessage
		var createdAt time.Time
		if err := rows.Scan(&eid, &convID, &contactName, &runID, &typ, &tool, &payload, &createdAt); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن لاگ‌ها")
			return
		}
		out = append(out, map[string]any{"id": eid, "conversation_id": convID, "contact_name": contactName, "run_id": runID, "type": typ, "tool_name": tool, "payload": payload, "created_at": createdAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "count": len(out)})
}

var _ = pgx.ErrNoRows
var _ = context.Background
