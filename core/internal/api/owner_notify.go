package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/channel"
	"github.com/foroushyar/foroushyar/core/internal/cryptoutil"
	"github.com/foroushyar/foroushyar/core/internal/notify"
)

// ownerSinks builds the notification sinks configured for a business: the
// owner's Telegram chat through the business bot, and/or a generic webhook.
func (s *Server) ownerSinks(ctx context.Context, businessID string) []notify.Sink {
	sinks := []notify.Sink{}
	var chatID, webhookURL string
	if err := s.pool.QueryRow(ctx,
		`SELECT owner_telegram_chat_id, owner_webhook_url FROM agent_settings WHERE business_id=$1`, businessID).
		Scan(&chatID, &webhookURL); err != nil {
		return sinks
	}
	if id, err := strconv.ParseInt(strings.TrimSpace(chatID), 10, 64); err == nil && id != 0 {
		var encCreds string
		if err := s.pool.QueryRow(ctx, `
			SELECT credentials FROM channels
			WHERE business_id=$1 AND type='telegram' AND status='active'
			ORDER BY created_at LIMIT 1`, businessID).Scan(&encCreds); err == nil && encCreds != "" {
			if plain, derr := cryptoutil.Decrypt(s.cfg.CredentialsKey, encCreds); derr == nil {
				if token, terr := channel.ParseTelegramCredentials(plain); terr == nil {
					sinks = append(sinks, &notify.TelegramSink{Token: token, ChatID: id, Client: s.telegram})
				}
			}
		}
	}
	webhookURL = strings.TrimSpace(webhookURL)
	if strings.HasPrefix(webhookURL, "http://") || strings.HasPrefix(webhookURL, "https://") {
		sinks = append(sinks, &notify.WebhookSink{URL: webhookURL, Client: &http.Client{Timeout: 8 * time.Second}})
	}
	return sinks
}

// notifyOwner records and dispatches one owner notification. It is
// best-effort: failures are logged, never returned, and the
// (business_id, dedupe_key) pair guarantees the owner is told at most once per
// event even when a tool call or webhook is retried.
func (s *Server) notifyOwner(ctx context.Context, businessID, kind, dedupeKey, title, text, url string) {
	if strings.TrimSpace(businessID) == "" || strings.TrimSpace(dedupeKey) == "" {
		return
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	sinks := s.ownerSinks(c, businessID)
	if len(sinks) == 0 {
		return
	}
	now := s.now()
	limit := s.cfg.OwnerNotifyPerMinute
	if limit <= 0 {
		limit = 20
	}
	var recent int
	if err := s.pool.QueryRow(c, `
		SELECT count(*) FROM owner_notifications
		WHERE business_id=$1 AND created_at > $2 AND status IN ('sent','failed')`,
		businessID, now.Add(-time.Minute)).Scan(&recent); err == nil && recent >= limit {
		_, _ = s.pool.Exec(c, `
			INSERT INTO owner_notifications(id,business_id,kind,dedupe_key,status,error)
			VALUES($1,$2,$3,$4,'throttled','rate_limited')
			ON CONFLICT (business_id,dedupe_key) DO NOTHING`, uuid.NewString(), businessID, kind, dedupeKey)
		s.log.Warn("owner notification throttled", "business_id", businessID, "kind", kind)
		return
	}
	payload, _ := json.Marshal(map[string]any{"title": title, "text": text, "url": url})
	tag, err := s.pool.Exec(c, `
		INSERT INTO owner_notifications(id,business_id,kind,dedupe_key,payload)
		VALUES($1,$2,$3,$4,$5::jsonb)
		ON CONFLICT (business_id,dedupe_key) DO NOTHING`, uuid.NewString(), businessID, kind, dedupeKey, string(payload))
	if err != nil || tag.RowsAffected() == 0 {
		return // already notified (or a DB hiccup): never double-notify
	}
	msg := notify.Message{Kind: kind, Title: title, Text: text, URL: url, At: now.Format(time.RFC3339)}
	sent, failed := notify.Dispatch(c, sinks, msg)
	if len(sent) > 0 {
		_, _ = s.pool.Exec(c, `UPDATE owner_notifications SET status='sent', sent_at=now(), error=$2 WHERE business_id=$1 AND dedupe_key=$3`,
			businessID, summarizeFailures(failed), dedupeKey)
		return
	}
	summary := summarizeFailures(failed)
	_, _ = s.pool.Exec(c, `UPDATE owner_notifications SET status='failed', error=$2 WHERE business_id=$1 AND dedupe_key=$3`,
		businessID, summary, dedupeKey)
	s.log.Warn("owner notification failed", "business_id", businessID, "kind", kind, "error", summary)
}

func summarizeFailures(failed map[string]string) string {
	if len(failed) == 0 {
		return ""
	}
	keys := make([]string, 0, len(failed))
	for k := range failed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+truncateRunes(failed[k], 200))
	}
	return strings.Join(parts, "; ")
}

func (s *Server) panelConvURL(convID string) string {
	if convID == "" {
		return s.cfg.PanelBaseURL
	}
	return s.cfg.PanelBaseURL + "/inbox?c=" + convID
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// convContactName returns the contact name of a conversation (best effort).
func (s *Server) convContactName(ctx context.Context, businessID, convID string) string {
	var name string
	_ = s.pool.QueryRow(ctx, `
		SELECT ct.name FROM conversations c
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		WHERE c.id=$1 AND c.business_id=$2`, convID, businessID).Scan(&name)
	if strings.TrimSpace(name) == "" {
		return "مشتری"
	}
	return name
}

func (s *Server) contactName(ctx context.Context, businessID, contactID string) string {
	var name string
	_ = s.pool.QueryRow(ctx, `SELECT name FROM contacts WHERE id=$1 AND business_id=$2`, contactID, businessID).Scan(&name)
	if strings.TrimSpace(name) == "" {
		return "مشتری"
	}
	return name
}

// --- owner notification settings endpoints ----------------------------------

// handleCreateTelegramLink issues a one-time code the owner sends to their
// business bot (/start <code>) to link the chat that receives notifications.
func (s *Server) handleCreateTelegramLink(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	ctx := r.Context()
	var botUsername string
	err := s.pool.QueryRow(ctx, `
		SELECT public_key FROM channels
		WHERE business_id=$1 AND type='telegram' AND status='active'
		ORDER BY created_at LIMIT 1`, id.BusinessID).Scan(&botUsername)
	if dbNotFound(err) || strings.TrimSpace(botUsername) == "" {
		writeErr(w, http.StatusConflict, "no_telegram_channel", "ابتدا ربات تلگرام فروشگاه را در بخش کانال‌ها متصل کنید.")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت کانال تلگرام")
		return
	}
	code := "fy" + strings.ToLower(auth.RandomToken(4))
	if _, err := s.pool.Exec(ctx, `UPDATE agent_settings SET owner_link_code=$2, updated_at=now() WHERE business_id=$1`, id.BusinessID, code); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ساخت کد اتصال")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":         code,
		"bot_username": botUsername,
		"deep_link":    "https://t.me/" + botUsername + "?start=" + code,
		"expires_note": "کد را در ربات تلگرام فروشگاه ارسال کنید؛ پس از اتصال، اعلان‌ها به همان گفتگو می‌رسد.",
	})
}

// handleDeleteTelegramLink unlinks the owner's Telegram chat.
func (s *Server) handleDeleteTelegramLink(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	if _, err := s.pool.Exec(r.Context(), `UPDATE agent_settings SET owner_telegram_chat_id='', owner_link_code='', updated_at=now() WHERE business_id=$1`, id.BusinessID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در قطع اتصال")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "telegram_linked": false})
}

// handleTestNotification sends a test notification through the configured sinks.
func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	ctx := r.Context()
	sinks := s.ownerSinks(ctx, id.BusinessID)
	if len(sinks) == 0 {
		writeErr(w, http.StatusBadRequest, "no_notification_sink", "هیچ مقصد اعلانی تنظیم نشده است؛ تلگرام مالک را متصل کنید یا آدرس وبهوک را وارد کنید.")
		return
	}
	msg := notify.Message{
		Kind:  "test",
		Title: "اعلان آزمایشی فروش‌یار",
		Text:  "این یک اعلان آزمایشی است؛ اتصال اعلان‌های مدیریت درست کار می‌کند. ✅",
		At:    s.now().Format(time.RFC3339),
	}
	sent, failed := notify.Dispatch(ctx, sinks, msg)
	writeJSON(w, http.StatusOK, map[string]any{"sent": sent, "failed": failed, "ok": len(sent) > 0})
}
