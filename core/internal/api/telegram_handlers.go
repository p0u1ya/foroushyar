package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/channel"
	"github.com/foroushyar/foroushyar/core/internal/cryptoutil"
)

// handleTelegramWebhook receives updates for one tenant bot. The URL only
// carries the channel id; authenticity comes from Telegram's secret-token
// header, which is unique per channel and compared in constant time.
func (s *Server) handleTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	channelID := urlParam(r, "channelID")
	if _, err := uuid.Parse(channelID); err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "کانال یافت نشد")
		return
	}
	var businessID, encCreds, secret, status string
	err := s.pool.QueryRow(r.Context(), `SELECT business_id, credentials, webhook_secret, status FROM channels WHERE id=$1 AND type='telegram'`, channelID).
		Scan(&businessID, &encCreds, &secret, &status)
	if err != nil || status != "active" {
		writeErr(w, http.StatusNotFound, "not_found", "کانال یافت نشد")
		return
	}
	gotSecret := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if secret == "" || !auth.SafeEqual(gotSecret, secret) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "secret نامعتبر است")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "بدنه نامعتبر است")
		return
	}
	var upd channel.TelegramUpdate
	if err := json.Unmarshal(raw, &upd); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "به‌روزرسانی تلگرام نامعتبر است")
		return
	}
	msg := upd.Message
	if msg == nil || msg.Chat == nil || msg.From == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
		return
	}
	if strings.TrimSpace(msg.Text) == "" && msg.Voice == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
		return
	}
	// Owner notification linking: the owner sends "/start <code>" to the
	// business bot; the code ties this chat to the business's notifications.
	if text := strings.TrimSpace(msg.Text); strings.HasPrefix(text, "/start") {
		fields := strings.Fields(text)
		code := ""
		if len(fields) > 1 {
			code = fields[1]
		}
		s.handleTelegramStart(r.Context(), businessID, encCreds, msg.Chat.ID, code)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "owner_link": true})
		return
	}
	contactName := strings.TrimSpace(msg.From.FirstName + " " + msg.From.LastName)
	if contactName == "" {
		contactName = "مشتری تلگرام"
	}
	in := inboundInput{
		BusinessID: businessID, ChannelID: channelID,
		ExternalID: strconv.FormatInt(msg.Chat.ID, 10), ContactName: contactName, Username: msg.From.Username,
		ExternalMessageID: fmt.Sprintf("tg:%s:%d", channelID, msg.MessageID),
		Meta:              map[string]any{"telegram_update_id": upd.UpdateID, "telegram_message_id": msg.MessageID},
	}
	if msg.Voice != nil {
		in.Kind = "voice"
		in.Text = ""
		in.Meta["voice_file_id"] = msg.Voice.FileID
		in.Meta["voice_duration"] = msg.Voice.Duration
		in.Meta["voice_mime_type"] = msg.Voice.MimeType
	} else {
		in.Kind = "text"
		in.Text = strings.TrimSpace(msg.Text)
	}
	res, err := s.ingestInbound(r.Context(), in)
	if err != nil {
		s.log.Error("telegram webhook ingest failed", "error", err.Error(), "channel_id", channelID)
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در پردازش پیام")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "conversation_id": res.ConversationID, "queued": res.Status == "bot"})
}

// handleTelegramStart links the owner's Telegram chat to the business so owner
// notifications reach it. A valid, unused code from the panel is required; the
// chat id is stored on agent_settings and the code is cleared.
func (s *Server) handleTelegramStart(ctx context.Context, businessID, encCreds string, chatID int64, code string) {
	send := func(text string) {
		plain, err := cryptoutil.Decrypt(s.cfg.CredentialsKey, encCreds)
		if err != nil {
			return
		}
		token, err := channel.ParseTelegramCredentials(plain)
		if err != nil {
			return
		}
		_, _ = s.telegram.SendMessage(ctx, token, chatID, text)
	}
	if code == "" {
		send("برای اتصال اعلان‌های مدیریت، از پنل فروشگاه کد اتصال بگیرید و روی دکمه «اتصال» بزنید.")
		return
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE agent_settings SET owner_telegram_chat_id=$3, owner_link_code='', updated_at=now()
		WHERE business_id=$1 AND owner_link_code=$2`, businessID, code, strconv.FormatInt(chatID, 10))
	if err != nil {
		s.log.Warn("owner telegram link failed", "error", err.Error(), "business_id", businessID)
		return
	}
	if tag.RowsAffected() == 0 {
		send("کد اتصال نامعتبر یا منقضی شده است. از پنل فروشگاه کد جدید بگیرید.")
		return
	}
	s.logEvent(ctx, businessID, "", "", "owner_linked", "", map[string]any{"chat_id": chatID})
	send("✅ اعلان‌های مدیریت فروشگاه فعال شد. از این پس سفارش‌های جدید، پرداخت‌ها، نوبت‌ها و گفتگوهای ارجاع‌شده را همین‌جا به شما اطلاع می‌دهم.")
}
