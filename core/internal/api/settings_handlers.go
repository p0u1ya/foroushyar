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

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/cryptoutil"
)

type workingDay struct {
	Open  string `json:"open"`
	Close string `json:"close"`
}

type cannedReply struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

type agentSettingsDTO struct {
	Tone                string          `json:"tone"`
	DiscountCapPercent  int             `json:"discount_cap_percent"`
	WorkingHours        json.RawMessage `json:"working_hours"`
	DeliveryPolicy      string          `json:"delivery_policy"`
	CannedReplies       json.RawMessage `json:"canned_replies"`
	FollowUpEnabled     bool            `json:"follow_up_enabled"`
	FollowUpDelayHours  int             `json:"follow_up_delay_hours"`
	FollowUpMaxAttempts int             `json:"follow_up_max_attempts"`
	FollowUpMaxPer24h   int             `json:"follow_up_max_per_24h"`
	Language            string          `json:"language"`
	ReminderHoursBefore int             `json:"reminder_hours_before"`
	ReminderText        string          `json:"reminder_text"`
	OwnerWebhookURL     string          `json:"owner_webhook_url"`
	OwnerTelegramChatID string          `json:"owner_telegram_chat_id"`
	OwnerTelegramLinked bool            `json:"owner_telegram_linked"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

type channelDTO struct {
	ID                string    `json:"id"`
	Type              string    `json:"type"`
	Name              string    `json:"name"`
	Status            string    `json:"status"`
	PublicKey         string    `json:"public_key"`
	BotUsername       string    `json:"bot_username,omitempty"`
	WebhookConfigured bool      `json:"webhook_configured"`
	WebhookURL        string    `json:"webhook_url,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

var weekDayKeys = []string{"sat", "sun", "mon", "tue", "wed", "thu", "fri"}

func validHHMM(v string) bool {
	if len(v) != 5 || v[2] != ':' {
		return false
	}
	h, e1 := strconv.Atoi(v[:2])
	m, e2 := strconv.Atoi(v[3:])
	return e1 == nil && e2 == nil && h >= 0 && h <= 23 && m >= 0 && m <= 59
}

func (s *Server) loadSettings(ctx context.Context, businessID string) (agentSettingsDTO, error) {
	var st agentSettingsDTO
	err := s.pool.QueryRow(ctx, `
		SELECT tone,discount_cap_percent,working_hours,delivery_policy,canned_replies,follow_up_enabled,
		       follow_up_delay_hours,follow_up_max_attempts,follow_up_max_per_24h,language,
		       reminder_hours_before,reminder_text,owner_webhook_url,owner_telegram_chat_id,updated_at
		FROM agent_settings WHERE business_id=$1`, businessID).Scan(
		&st.Tone, &st.DiscountCapPercent, &st.WorkingHours, &st.DeliveryPolicy, &st.CannedReplies,
		&st.FollowUpEnabled, &st.FollowUpDelayHours, &st.FollowUpMaxAttempts, &st.FollowUpMaxPer24h, &st.Language,
		&st.ReminderHoursBefore, &st.ReminderText, &st.OwnerWebhookURL, &st.OwnerTelegramChatID, &st.UpdatedAt)
	st.OwnerTelegramLinked = strings.TrimSpace(st.OwnerTelegramChatID) != ""
	return st, err
}

func (s *Server) loadChannels(ctx context.Context, businessID string) ([]channelDTO, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id,type,name,status,public_key,credentials,created_at
		FROM channels WHERE business_id=$1 ORDER BY created_at`, businessID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []channelDTO{}
	for rows.Next() {
		var c channelDTO
		var creds string
		if err := rows.Scan(&c.ID, &c.Type, &c.Name, &c.Status, &c.PublicKey, &creds, &c.CreatedAt); err != nil {
			return nil, err
		}
		if c.Type == "telegram" {
			c.BotUsername = c.PublicKey
			c.PublicKey = ""
			c.WebhookConfigured = s.cfg.TelegramWebhookBase != ""
			if c.WebhookConfigured {
				c.WebhookURL = s.cfg.TelegramWebhookBase + "/webhooks/telegram/" + c.ID
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	st, err := s.loadSettings(r.Context(), id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت تنظیمات")
		return
	}
	chs, err := s.loadChannels(r.Context(), id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت کانال‌ها")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":                         st,
		"channels":                         chs,
		"public_base_url":                  s.cfg.PublicBaseURL,
		"payment_provider":                 s.cfg.PaymentProvider,
		"telegram_webhook_base_configured": s.cfg.TelegramWebhookBase != "",
	})
}

func validateSettings(in *agentSettingsDTO) error {
	in.Tone = strings.ToLower(strings.TrimSpace(in.Tone))
	switch in.Tone {
	case "friendly", "professional", "playful":
	default:
		return errors.New("لحن باید friendly، professional یا playful باشد")
	}
	if in.DiscountCapPercent < 0 || in.DiscountCapPercent > 100 {
		return errors.New("سقف تخفیف باید بین ۰ تا ۱۰۰ باشد")
	}
	var wh map[string]*workingDay
	if err := json.Unmarshal(in.WorkingHours, &wh); err != nil {
		return errors.New("ساختار ساعات کاری نامعتبر است")
	}
	for _, k := range weekDayKeys {
		day, ok := wh[k]
		if !ok {
			return fmt.Errorf("روز %s در ساعات کاری مشخص نشده است", k)
		}
		if day == nil {
			continue
		}
		if !validHHMM(day.Open) || !validHHMM(day.Close) {
			return fmt.Errorf("ساعت روز %s باید به شکل HH:MM باشد", k)
		}
		if day.Close <= day.Open {
			return fmt.Errorf("ساعت بستن روز %s باید بعد از ساعت باز شدن باشد", k)
		}
	}
	cleanWH, _ := json.Marshal(wh)
	in.WorkingHours = cleanWH
	in.DeliveryPolicy = strings.TrimSpace(in.DeliveryPolicy)
	if len([]rune(in.DeliveryPolicy)) > 1000 {
		return errors.New("سیاست ارسال حداکثر ۱۰۰۰ کاراکتر است")
	}
	var replies []cannedReply
	if err := json.Unmarshal(in.CannedReplies, &replies); err != nil {
		return errors.New("ساختار پاسخ‌های آماده نامعتبر است")
	}
	if len(replies) > 30 {
		return errors.New("حداکثر ۳۰ پاسخ آماده مجاز است")
	}
	seen := map[string]bool{}
	cleanReplies := make([]cannedReply, 0, len(replies))
	for _, cr := range replies {
		cr.Key = strings.ToLower(strings.TrimSpace(cr.Key))
		cr.Title = strings.TrimSpace(cr.Title)
		cr.Text = strings.TrimSpace(cr.Text)
		if cr.Key == "" || len(cr.Key) > 40 || seen[cr.Key] {
			return errors.New("کلید پاسخ‌های آماده باید یکتا و حداکثر ۴۰ کاراکتر باشد")
		}
		if len([]rune(cr.Title)) < 1 || len([]rune(cr.Title)) > 80 || len([]rune(cr.Text)) < 1 || len([]rune(cr.Text)) > 1000 {
			return errors.New("عنوان یا متن پاسخ آماده نامعتبر است")
		}
		seen[cr.Key] = true
		cleanReplies = append(cleanReplies, cr)
	}
	cleanCR, _ := json.Marshal(cleanReplies)
	in.CannedReplies = cleanCR
	if in.FollowUpDelayHours < 1 || in.FollowUpDelayHours > 720 {
		return errors.New("فاصله پیگیری باید بین ۱ تا ۷۲۰ ساعت باشد")
	}
	if in.FollowUpMaxAttempts < 0 || in.FollowUpMaxAttempts > 10 {
		return errors.New("حداکثر تعداد پیگیری باید بین ۰ تا ۱۰ باشد")
	}
	if in.FollowUpMaxPer24h < 0 || in.FollowUpMaxPer24h > 20 {
		return errors.New("سقف پیگیری ۲۴ ساعته باید بین ۰ تا ۲۰ باشد")
	}
	if in.Language != "fa" && in.Language != "en" {
		return errors.New("زبان باید fa یا en باشد")
	}
	if in.ReminderHoursBefore < 0 || in.ReminderHoursBefore > 168 {
		return errors.New("یادآوری نوبت باید بین ۰ (خاموش) تا ۱۶۸ ساعت باشد")
	}
	in.ReminderText = strings.TrimSpace(in.ReminderText)
	if len([]rune(in.ReminderText)) > 500 {
		return errors.New("متن یادآوری حداکثر ۵۰۰ کاراکتر است")
	}
	in.OwnerWebhookURL = strings.TrimSpace(in.OwnerWebhookURL)
	if in.OwnerWebhookURL != "" {
		if len(in.OwnerWebhookURL) > 500 || (!strings.HasPrefix(in.OwnerWebhookURL, "https://") && !strings.HasPrefix(in.OwnerWebhookURL, "http://")) {
			return errors.New("آدرس وبهوک باید با http یا https شروع شود")
		}
	}
	return nil
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var in agentSettingsDTO
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	if err := validateSettings(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	_, err := s.pool.Exec(r.Context(), `
		UPDATE agent_settings SET tone=$2,discount_cap_percent=$3,working_hours=$4::jsonb,delivery_policy=$5,
		       canned_replies=$6::jsonb,follow_up_enabled=$7,follow_up_delay_hours=$8,follow_up_max_attempts=$9,
		       follow_up_max_per_24h=$10,language=$11,reminder_hours_before=$12,reminder_text=$13,owner_webhook_url=$14,updated_at=now()
		WHERE business_id=$1`,
		id.BusinessID, in.Tone, in.DiscountCapPercent, string(in.WorkingHours), in.DeliveryPolicy, string(in.CannedReplies),
		in.FollowUpEnabled, in.FollowUpDelayHours, in.FollowUpMaxAttempts, in.FollowUpMaxPer24h, in.Language,
		in.ReminderHoursBefore, in.ReminderText, in.OwnerWebhookURL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ذخیره تنظیمات")
		return
	}
	st, err := s.loadSettings(r.Context(), id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن تنظیمات")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleCreateWebChannel(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		req.Name = "چت وب‌سایت"
	}
	if len([]rune(req.Name)) > 80 {
		writeErr(w, http.StatusBadRequest, "invalid_name", "نام کانال حداکثر ۸۰ کاراکتر است")
		return
	}
	channelID := uuid.NewString()
	key := "web_" + auth.RandomToken(16)
	var createdAt time.Time
	if err := s.pool.QueryRow(r.Context(), `INSERT INTO channels(id,business_id,type,name,public_key) VALUES($1,$2,'web',$3,$4) RETURNING created_at`,
		channelID, id.BusinessID, req.Name, key).Scan(&createdAt); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد کانال وب")
		return
	}
	writeJSON(w, http.StatusCreated, channelDTO{ID: channelID, Type: "web", Name: req.Name, Status: "active", PublicKey: key, CreatedAt: createdAt})
}

func (s *Server) handleConnectTelegram(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var req struct {
		Name     string `json:"name"`
		BotToken string `json:"bot_token"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	req.BotToken = strings.TrimSpace(req.BotToken)
	req.Name = strings.TrimSpace(req.Name)
	if req.BotToken == "" || len(req.BotToken) > 200 || !strings.Contains(req.BotToken, ":") {
		writeErr(w, http.StatusBadRequest, "invalid_token", "توکن ربات تلگرام نامعتبر است")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	username := ""
	if s.cfg.TelegramValidate {
		me, err := s.telegram.GetMe(ctx, req.BotToken)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_token", "توکن توسط تلگرام تأیید نشد")
			return
		}
		username = me.Username
	}
	if req.Name == "" {
		req.Name = "ربات تلگرام"
		if username != "" {
			req.Name += " @" + username
		}
	}
	credsJSON, _ := json.Marshal(map[string]string{"bot_token": req.BotToken})
	enc, err := cryptoutil.Encrypt(s.cfg.CredentialsKey, string(credsJSON))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در رمزنگاری اطلاعات کانال")
		return
	}
	channelID := uuid.NewString()
	secret := auth.RandomToken(24)
	var createdAt time.Time
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO channels(id,business_id,type,name,credentials,public_key,webhook_secret)
		VALUES($1,$2,'telegram',$3,$4,$5,$6) RETURNING created_at`,
		channelID, id.BusinessID, req.Name, enc, username, secret).Scan(&createdAt); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ذخیره کانال تلگرام")
		return
	}
	dto := channelDTO{ID: channelID, Type: "telegram", Name: req.Name, Status: "active", BotUsername: username, CreatedAt: createdAt}
	if s.cfg.TelegramWebhookBase != "" {
		hookURL := s.cfg.TelegramWebhookBase + "/webhooks/telegram/" + channelID
		if err := s.telegram.SetWebhook(ctx, req.BotToken, hookURL, secret); err != nil {
			_, _ = s.pool.Exec(context.Background(), `DELETE FROM channels WHERE id=$1 AND business_id=$2`, channelID, id.BusinessID)
			writeErr(w, http.StatusBadGateway, "webhook_failed", "ثبت وبهوک در تلگرام ناموفق بود؛ آدرس عمومی سرور را بررسی کنید")
			return
		}
		dto.WebhookConfigured = true
		dto.WebhookURL = hookURL
	}
	writeJSON(w, http.StatusCreated, dto)
}

func (s *Server) handleRegisterTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	channelID := urlParam(r, "id")
	if s.cfg.TelegramWebhookBase == "" {
		writeErr(w, http.StatusBadRequest, "webhook_base_missing", "TELEGRAM_WEBHOOK_BASE_URL تنظیم نشده است")
		return
	}
	var enc, secret string
	err := s.pool.QueryRow(r.Context(), `SELECT credentials,webhook_secret FROM channels WHERE id=$1 AND business_id=$2 AND type='telegram'`, channelID, id.BusinessID).Scan(&enc, &secret)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "کانال تلگرام یافت نشد")
		return
	}
	plain, err := cryptoutil.Decrypt(s.cfg.CredentialsKey, enc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن اطلاعات کانال")
		return
	}
	var creds struct {
		BotToken string `json:"bot_token"`
	}
	_ = json.Unmarshal([]byte(plain), &creds)
	hookURL := s.cfg.TelegramWebhookBase + "/webhooks/telegram/" + channelID
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := s.telegram.SetWebhook(ctx, creds.BotToken, hookURL, secret); err != nil {
		writeErr(w, http.StatusBadGateway, "webhook_failed", "ثبت وبهوک در تلگرام ناموفق بود")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhook_configured": true, "webhook_url": hookURL})
}

func (s *Server) handleDisableChannel(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	channelID := urlParam(r, "id")
	tag, err := s.pool.Exec(r.Context(), `UPDATE channels SET status='disabled', updated_at=now() WHERE id=$1 AND business_id=$2`, channelID, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در غیرفعال‌سازی کانال")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "کانال یافت نشد")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
