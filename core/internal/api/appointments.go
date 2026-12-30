package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

const defaultReminderText = "سلام {name} عزیز! 👋 یادآوری می‌کنم نوبت شما برای {service} در {time} است. اگر نیاز به تغییر زمان دارید همین‌جا بفرمایید."

type appointmentDTO struct {
	ID             string     `json:"id"`
	Status         string     `json:"status"`
	ServiceID      string     `json:"service_id"`
	ServiceName    string     `json:"service_name"`
	ConversationID string     `json:"conversation_id"`
	ContactName    string     `json:"contact_name"`
	StartsAt       time.Time  `json:"starts_at"`
	EndsAt         time.Time  `json:"ends_at"`
	DateISO        string     `json:"date_iso"`
	JalaliLabel    string     `json:"jalali_label"`
	TimeLabel      string     `json:"time_label"`
	PriceToman     int64      `json:"price_toman"`
	PriceLabel     string     `json:"price_label"`
	ReminderSentAt *time.Time `json:"reminder_sent_at"`
	CancelledAt    *time.Time `json:"cancelled_at"`
	CompletedAt    *time.Time `json:"completed_at"`
	CancelledBy    string     `json:"cancelled_by"`
	CreatedAt      time.Time  `json:"created_at"`
}

type appointmentFilter struct {
	From           *time.Time
	To             *time.Time
	Status         string
	ConversationID string
	ContactID      string
	AppointmentID  string
	Upcoming       bool
	Limit          int
}

const appointmentSelect = `
	SELECT a.id, a.status, a.service_id, ci.name, a.conversation_id, ct.name, a.starts_at, a.ends_at,
	       ci.price_toman, a.reminder_sent_at, a.cancelled_at, a.completed_at, a.cancelled_by, a.created_at
	FROM appointments a
	JOIN catalog_items ci ON ci.id=a.service_id AND ci.business_id=a.business_id
	JOIN conversations c ON c.id=a.conversation_id AND c.business_id=a.business_id
	JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id`

func scanAppointment(row interface{ Scan(...any) error }) (appointmentDTO, error) {
	var a appointmentDTO
	err := row.Scan(&a.ID, &a.Status, &a.ServiceID, &a.ServiceName, &a.ConversationID, &a.ContactName, &a.StartsAt, &a.EndsAt,
		&a.PriceToman, &a.ReminderSentAt, &a.CancelledAt, &a.CompletedAt, &a.CancelledBy, &a.CreatedAt)
	if err != nil {
		return a, err
	}
	tehran := a.StartsAt.In(jalali.Tehran())
	a.DateISO = tehran.Format("2006-01-02")
	a.JalaliLabel = jalali.FormatDateTime(a.StartsAt)
	a.TimeLabel = jalali.ToPersianDigits(tehran.Format("15:04"))
	a.PriceLabel = jalali.FormatToman(a.PriceToman)
	return a, nil
}

func (s *Server) listAppointments(ctx context.Context, businessID string, f appointmentFilter) ([]appointmentDTO, error) {
	where := []string{"a.business_id=$1"}
	args := []any{businessID}
	add := func(cond string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.Status != "" {
		add("a.status=$%d", f.Status)
	}
	if f.ConversationID != "" {
		add("a.conversation_id=$%d", f.ConversationID)
	}
	if f.ContactID != "" {
		add("a.contact_id=$%d", f.ContactID)
	}
	if f.AppointmentID != "" {
		add("a.id=$%d", f.AppointmentID)
	}
	if f.From != nil {
		add("a.starts_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("a.starts_at < $%d", *f.To)
	}
	if f.Upcoming {
		add("a.starts_at >= $%d", s.now())
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	args = append(args, limit)
	rows, err := s.pool.Query(ctx, appointmentSelect+`
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY a.starts_at ASC
		LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []appointmentDTO{}
	for rows.Next() {
		a, err := scanAppointment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// parseTehranDate parses YYYY-MM-DD as midnight in Tehran.
func parseTehranDate(raw string) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(raw), jalali.Tehran())
	if err != nil {
		return time.Time{}, errors.New("تاریخ باید به شکل YYYY-MM-DD باشد")
	}
	return t, nil
}

func (s *Server) handleListAppointments(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	q := r.URL.Query()
	filter := appointmentFilter{ConversationID: strings.TrimSpace(q.Get("conversation_id")), Limit: 200}
	switch q.Get("status") {
	case "booked", "completed", "cancelled":
		filter.Status = q.Get("status")
	}
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		from, err := parseTehranDate(raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_date", err.Error())
			return
		}
		filter.From = &from
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		to, err := parseTehranDate(raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_date", err.Error())
			return
		}
		end := to.AddDate(0, 0, 1) // "to" is inclusive: everything before the next midnight
		filter.To = &end
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		filter.Limit = n
	}
	list, err := s.listAppointments(r.Context(), id.BusinessID, filter)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت نوبت‌ها")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"appointments": list, "count": len(list)})
}

func (s *Server) writeAppointmentResult(w http.ResponseWriter, ctx context.Context, businessID, appointmentID string) {
	list, err := s.listAppointments(ctx, businessID, appointmentFilter{AppointmentID: appointmentID, Limit: 1})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن نوبت")
		return
	}
	if len(list) == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "نوبت یافت نشد")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "appointment": list[0]})
}

// handleCancelAppointment cancels a booked appointment (owner or operator),
// frees the slot and tells the customer in the conversation.
func (s *Server) handleCancelAppointment(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	apptID := urlParam(r, "id")
	if _, err := uuid.Parse(apptID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه نوبت نامعتبر است")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ارتباط با پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)
	var status, convID, serviceName string
	var startsAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT a.status, a.conversation_id, a.starts_at, ci.name
		FROM appointments a JOIN catalog_items ci ON ci.id=a.service_id AND ci.business_id=a.business_id
		WHERE a.id=$1 AND a.business_id=$2 FOR UPDATE OF a`, apptID, id.BusinessID).Scan(&status, &convID, &startsAt, &serviceName)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "نوبت یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت نوبت")
		return
	}
	switch status {
	case "cancelled":
		writeErr(w, http.StatusConflict, "already_cancelled", "این نوبت قبلاً لغو شده است")
		return
	case "booked":
	case "completed":
		writeErr(w, http.StatusConflict, "invalid_state", "نوبت تکمیل‌شده قابل لغو نیست")
		return
	default:
		writeErr(w, http.StatusConflict, "invalid_state", "وضعیت نوبت اجازه لغو نمی‌دهد")
		return
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE appointments SET status='cancelled', cancelled_at=$2, cancelled_by='owner' WHERE id=$1 AND business_id=$3`, apptID, now, id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در لغو نوبت")
		return
	}
	msg := fmt.Sprintf("نوبت شما برای %s در %s توسط فروشگاه لغو شد. اگر بخواهید می‌توانید زمان دیگری رزرو کنید.", serviceName, jalali.FormatDateTime(startsAt))
	if _, err := tx.Exec(ctx, insertOutboundMessageSQL, uuid.NewString(), id.BusinessID, convID, msg, "appointment_cancelled:"+apptID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت پیام")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت لغو نوبت")
		return
	}
	s.logEvent(ctx, id.BusinessID, convID, "", "appointment_cancelled", "", map[string]any{"appointment_id": apptID, "by": "owner", "by_user": id.UserID})
	s.deliverByIdem(ctx, id.BusinessID, "appointment_cancelled:"+apptID)
	s.writeAppointmentResult(w, ctx, id.BusinessID, apptID)
}

// handleCompleteAppointment marks a booked appointment as completed.
func (s *Server) handleCompleteAppointment(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	apptID := urlParam(r, "id")
	if _, err := uuid.Parse(apptID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه نوبت نامعتبر است")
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
	err = tx.QueryRow(ctx, `SELECT status, conversation_id FROM appointments WHERE id=$1 AND business_id=$2 FOR UPDATE`, apptID, id.BusinessID).Scan(&status, &convID)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "نوبت یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت نوبت")
		return
	}
	if status != "booked" {
		writeErr(w, http.StatusConflict, "invalid_state", "فقط نوبت رزرو‌شده را می‌توان تکمیل‌شده کرد")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE appointments SET status='completed', completed_at=$2 WHERE id=$1 AND business_id=$3`, apptID, s.now(), id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت تکمیل نوبت")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت تکمیل نوبت")
		return
	}
	s.logEvent(ctx, id.BusinessID, convID, "", "appointment_completed", "", map[string]any{"appointment_id": apptID, "by_user": id.UserID})
	s.writeAppointmentResult(w, ctx, id.BusinessID, apptID)
}

// --- agent tools: the customer's own appointments ---------------------------

// toolListAppointments returns the conversation contact's upcoming booked
// appointments, so the agent can answer "what appointments do I have?" and
// pick an id to cancel.
func (s *Server) toolListAppointments(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct{}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, err := func() (any, error) {
		ctx := r.Context()
		var contactID string
		if err := s.pool.QueryRow(ctx, `SELECT contact_id FROM conversations WHERE id=$1 AND business_id=$2`, c.Cid, c.Bid).Scan(&contactID); err != nil {
			if dbNotFound(err) {
				return nil, terr(http.StatusNotFound, "conversation_not_found", "گفتگو یافت نشد")
			}
			return nil, err
		}
		rows, err := s.pool.Query(ctx, `
			SELECT a.id, a.service_id, ci.name, a.starts_at, ci.price_toman
			FROM appointments a JOIN catalog_items ci ON ci.id=a.service_id AND ci.business_id=a.business_id
			WHERE a.business_id=$1 AND a.contact_id=$2 AND a.status='booked' AND a.starts_at >= $3
			ORDER BY a.starts_at ASC LIMIT 10`, c.Bid, contactID, s.now())
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		appts := []map[string]any{}
		for rows.Next() {
			var id, serviceID, name string
			var startsAt time.Time
			var price int64
			if err := rows.Scan(&id, &serviceID, &name, &startsAt, &price); err != nil {
				return nil, err
			}
			appts = append(appts, map[string]any{
				"appointment_id": id, "service_id": serviceID, "service_name": name,
				"start_iso":    startsAt.In(jalali.Tehran()).Format(time.RFC3339),
				"jalali_label": jalali.FormatDateTime(startsAt), "time_label": jalali.ToPersianDigits(startsAt.In(jalali.Tehran()).Format("15:04")),
				"price_toman": price, "price_label": jalali.FormatToman(price),
			})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return map[string]any{"appointments": appts, "count": len(appts)}, nil
	}()
	s.writeToolResult(w, r.Context(), c, "get_my_appointments", map[string]any{}, data, false, start, err)
}

// toolCancelAppointment cancels one of the conversation's own upcoming
// appointments. Business-rule failures come back as ok=true with cancelled=false.
func (s *Server) toolCancelAppointment(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		AppointmentID string `json:"appointment_id"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "cancel_appointment", req, func() (any, error) {
		if _, err := uuid.Parse(req.AppointmentID); err != nil {
			return map[string]any{"cancelled": false, "reason": "not_found", "message": "نوبتی با این شناسه پیدا نشد."}, nil
		}
		ctx := r.Context()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		var status, serviceName string
		var startsAt time.Time
		err = tx.QueryRow(ctx, `
			SELECT a.status, a.starts_at, ci.name
			FROM appointments a JOIN catalog_items ci ON ci.id=a.service_id AND ci.business_id=a.business_id
			WHERE a.id=$1 AND a.business_id=$2 AND a.conversation_id=$3 FOR UPDATE OF a`,
			req.AppointmentID, c.Bid, c.Cid).Scan(&status, &startsAt, &serviceName)
		if dbNotFound(err) {
			return map[string]any{"cancelled": false, "reason": "not_found", "message": "نوبتی با این شناسه برای شما پیدا نشد."}, nil
		}
		if err != nil {
			return nil, err
		}
		if status == "cancelled" {
			return map[string]any{"cancelled": false, "reason": "not_booked", "message": "این نوبت قبلاً لغو شده است."}, nil
		}
		if status != "booked" {
			return map[string]any{"cancelled": false, "reason": "not_booked", "message": "این نوبت قابل لغو نیست."}, nil
		}
		if startsAt.Before(s.now()) {
			return map[string]any{"cancelled": false, "reason": "in_past", "message": "این نوبت گذشته است و لغو آن ممکن نیست؛ لطفاً با فروشگاه تماس بگیرید."}, nil
		}
		now := s.now()
		if _, err := tx.Exec(ctx, `UPDATE appointments SET status='cancelled', cancelled_at=$2, cancelled_by='customer' WHERE id=$1 AND business_id=$3`, req.AppointmentID, now, c.Bid); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		label := jalali.FormatDateTime(startsAt)
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "appointment_cancelled", "", map[string]any{"appointment_id": req.AppointmentID, "by": "customer"})
		s.notifyOwner(ctx, c.Bid, "appointment_cancelled", "appointment_cancelled:"+req.AppointmentID, "نوبت لغو شد",
			fmt.Sprintf("مشتری: %s\nخدمت: %s\nزمان: %s\nلغو توسط مشتری", s.convContactName(ctx, c.Bid, c.Cid), serviceName, label),
			s.panelConvURL(c.Cid))
		return map[string]any{
			"cancelled": true, "appointment_id": req.AppointmentID, "service_name": serviceName,
			"jalali_label": label, "message": "نوبت شما لغو شد.",
		}, nil
	})
	s.writeToolResult(w, r.Context(), c, "cancel_appointment", req, data, cached, start, err)
}

// --- appointment reminders --------------------------------------------------

func reminderText(template, name, service, when string) string {
	t := strings.TrimSpace(template)
	if t == "" {
		t = defaultReminderText
	}
	out := strings.NewReplacer("{name}", name, "{service}", service, "{time}", when).Replace(t)
	return truncateRunes(strings.TrimSpace(out), 1000)
}

// SendAppointmentReminders sends one reminder per upcoming booked appointment
// that falls inside the configured reminder window, only while the business is
// open today, and only once per appointment.
func (s *Server) SendAppointmentReminders(ctx context.Context, now time.Time) (int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT business_id, reminder_hours_before, reminder_text, working_hours
		FROM agent_settings WHERE reminder_hours_before > 0`)
	if err != nil {
		return 0, err
	}
	type tenant struct {
		businessID string
		hours      int
		text       string
		working    []byte
	}
	var tenants []tenant
	for rows.Next() {
		var t tenant
		if err := rows.Scan(&t.businessID, &t.hours, &t.text, &t.working); err != nil {
			rows.Close()
			return 0, err
		}
		tenants = append(tenants, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sent := 0
	for _, t := range tenants {
		wh, err := ParseWorkingHours(t.working)
		if err != nil {
			continue
		}
		nowT := now.In(jalali.Tehran())
		today := time.Date(nowT.Year(), nowT.Month(), nowT.Day(), 0, 0, 0, 0, jalali.Tehran())
		open, closeT, ok, err := DayWindow(today, wh[DayKey(nowT.Weekday())])
		if err != nil || !ok || nowT.Before(open) || !nowT.Before(closeT) {
			continue // never send reminders outside working hours
		}
		n, err := s.sendRemindersForTenant(ctx, t.businessID, t.hours, t.text, now)
		if err != nil {
			return sent, err
		}
		sent += n
	}
	return sent, nil
}

func (s *Server) sendRemindersForTenant(ctx context.Context, businessID string, hours int, template string, now time.Time) (int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.conversation_id, a.starts_at, ci.name, ct.name
		FROM appointments a
		JOIN catalog_items ci ON ci.id=a.service_id AND ci.business_id=a.business_id
		JOIN conversations c ON c.id=a.conversation_id AND c.business_id=a.business_id
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		WHERE a.business_id=$1 AND a.status='booked' AND a.reminder_sent_at IS NULL
		  AND a.starts_at > $2 AND a.starts_at <= $3 AND c.status <> 'closed'
		ORDER BY a.starts_at ASC LIMIT 100`, businessID, now, now.Add(time.Duration(hours)*time.Hour))
	if err != nil {
		return 0, err
	}
	type due struct {
		id, convID, service, contact string
		startsAt                     time.Time
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.convID, &d.startsAt, &d.service, &d.contact); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sent := 0
	for _, d := range list {
		ok, err := s.sendOneReminder(ctx, businessID, d.id, d.convID, d.contact, d.service, d.startsAt, template, now)
		if err != nil {
			return sent, err
		}
		if ok {
			sent++
		}
	}
	return sent, nil
}

func (s *Server) sendOneReminder(ctx context.Context, businessID, apptID, convID, contactName, serviceName string, startsAt time.Time, template string, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE appointments SET reminder_sent_at=$2 WHERE id=$1 AND business_id=$3 AND reminder_sent_at IS NULL AND status='booked'`, apptID, now, businessID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil // already reminded (or no longer booked) by a concurrent sweep
	}
	text := reminderText(template, contactName, serviceName, jalali.FormatDateTime(startsAt))
	if _, err := tx.Exec(ctx, insertOutboundMessageSQL, uuid.NewString(), businessID, convID, text, "appointment_reminder:"+apptID); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	s.logEvent(ctx, businessID, convID, "", "appointment_reminder", "", map[string]any{"appointment_id": apptID, "starts_at": startsAt.Format(time.RFC3339)})
	s.deliverByIdem(ctx, businessID, "appointment_reminder:"+apptID)
	return true, nil
}
