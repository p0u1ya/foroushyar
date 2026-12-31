package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

//go:embed static/widget.js
var widgetJS []byte

var sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,100}$`)

func (s *Server) handleWidgetJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(widgetJS)
}

func clientIP(r *http.Request) string {
	if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
		return ip
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if first := strings.TrimSpace(strings.Split(xff, ",")[0]); first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func (s *Server) publicRateLimit(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := urlParam(r, "key")
		rk := fmt.Sprintf("fy:rl:public:%s:%s:%d", key, clientIP(r), s.now().Unix()/60)
		n, err := s.rdb.Incr(r.Context(), rk).Result()
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "rate_limit_unavailable", "سرویس موقتاً در دسترس نیست")
			return
		}
		if n == 1 {
			_ = s.rdb.Expire(r.Context(), rk, 2*time.Minute).Err()
		}
		if n > int64(s.cfg.PublicRateLimitPerMin) {
			writeErr(w, http.StatusTooManyRequests, "rate_limited", "تعداد پیام‌ها زیاد است؛ کمی بعد دوباره تلاش کنید")
			return
		}
		next(w, r)
	}
}

type webChannel struct {
	ID           string
	BusinessID   string
	Name         string
	Status       string
	BusinessName string
}

func (s *Server) lookupWebChannel(ctx context.Context, key string) (webChannel, error) {
	var ch webChannel
	if key == "" || len(key) > 100 {
		return ch, errNotFound
	}
	err := s.pool.QueryRow(ctx, `
		SELECT ch.id, ch.business_id, ch.name, ch.status, b.name
		FROM channels ch JOIN businesses b ON b.id=ch.business_id
		WHERE ch.type='web' AND ch.public_key=$1`, key).Scan(&ch.ID, &ch.BusinessID, &ch.Name, &ch.Status, &ch.BusinessName)
	if err != nil {
		return ch, err
	}
	if ch.Status != "active" {
		return ch, errNotFound
	}
	return ch, nil
}

func (s *Server) handleWebChatConfig(w http.ResponseWriter, r *http.Request) {
	ch, err := s.lookupWebChannel(r.Context(), urlParam(r, "key"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "چت وب یافت نشد")
		return
	}
	greeting := fmt.Sprintf("سلام! 👋 به %s خوش آمدید. چطور می‌توانم کمکتان کنم؟", ch.BusinessName)
	if st, err := s.loadSettings(r.Context(), ch.BusinessID); err == nil {
		var replies []cannedReply
		if json.Unmarshal(st.CannedReplies, &replies) == nil {
			for _, cr := range replies {
				if cr.Key == "greeting" && cr.Text != "" {
					greeting = cr.Text
					break
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"business_name": ch.BusinessName,
		"channel_name":  ch.Name,
		"greeting":      greeting,
	})
}

func (s *Server) handleWebChatSend(w http.ResponseWriter, r *http.Request) {
	ch, err := s.lookupWebChannel(r.Context(), urlParam(r, "key"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "چت وب یافت نشد")
		return
	}
	var req struct {
		SessionID       string `json:"session_id"`
		Text            string `json:"text"`
		ClientMessageID string `json:"client_message_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	if !sessionIDRe.MatchString(req.SessionID) {
		writeErr(w, http.StatusBadRequest, "invalid_session", "شناسه نشست نامعتبر است")
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if n := len([]rune(req.Text)); n < 1 || n > 2000 {
		writeErr(w, http.StatusBadRequest, "invalid_text", "متن پیام باید بین ۱ تا ۲۰۰۰ کاراکتر باشد")
		return
	}
	idem := ""
	if req.ClientMessageID != "" {
		if !sessionIDRe.MatchString(req.ClientMessageID) {
			writeErr(w, http.StatusBadRequest, "invalid_client_message_id", "شناسه پیام نامعتبر است")
			return
		}
		idem = "web:" + req.SessionID + ":" + req.ClientMessageID
	}
	res, err := s.ingestInbound(r.Context(), inboundInput{
		BusinessID: ch.BusinessID, ChannelID: ch.ID, ExternalID: "web:" + req.SessionID,
		ContactName: "مهمان وب", Text: req.Text, Kind: "text", IdempotencyKey: idem,
		Meta: map[string]any{"source": "webchat"},
	})
	if err != nil {
		s.log.Error("webchat ingest failed", "error", err.Error())
		writeErr(w, http.StatusInternalServerError, "internal_error", "ارسال پیام ناموفق بود")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"message_id": res.MessageID, "seq": res.Seq, "conversation_id": res.ConversationID,
		"queued": res.Status == "bot", "deduplicated": !res.Inserted,
	})
}

func (s *Server) handleWebChatPoll(w http.ResponseWriter, r *http.Request) {
	ch, err := s.lookupWebChannel(r.Context(), urlParam(r, "key"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "چت وب یافت نشد")
		return
	}
	// Prefer the header so the session id (a bearer secret for the chat) does
	// not end up in proxy access logs; query fallback keeps older clients working.
	session := strings.TrimSpace(r.Header.Get("X-Chat-Session"))
	if session == "" {
		session = r.URL.Query().Get("session_id")
	}
	if !sessionIDRe.MatchString(session) {
		writeErr(w, http.StatusBadRequest, "invalid_session", "شناسه نشست نامعتبر است")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if after < 0 {
		after = 0
	}
	var convID, status string
	err = s.pool.QueryRow(r.Context(), `
		SELECT c.id, c.status FROM conversations c
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		WHERE c.business_id=$1 AND c.channel_id=$2 AND ct.external_id=$3
		ORDER BY c.created_at DESC LIMIT 1`, ch.BusinessID, ch.ID, "web:"+session).Scan(&convID, &status)
	if dbNotFound(err) {
		writeJSON(w, http.StatusOK, map[string]any{"messages": []any{}, "status": "new", "now_jalali": jalali.FormatDateTime(s.now())})
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت پیام‌ها")
		return
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT seq, sender, direction, content, kind, created_at
		FROM messages WHERE conversation_id=$1 AND business_id=$2 AND seq > $3 ORDER BY seq ASC LIMIT 100`, convID, ch.BusinessID, after)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت پیام‌ها")
		return
	}
	defer rows.Close()
	msgs := []map[string]any{}
	for rows.Next() {
		var seq int64
		var sender, direction, content, kind string
		var createdAt time.Time
		if err := rows.Scan(&seq, &sender, &direction, &content, &kind, &createdAt); err != nil {
			continue
		}
		msgs = append(msgs, map[string]any{"seq": seq, "sender": sender, "direction": direction, "content": content, "kind": kind, "created_at": createdAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs, "status": status, "now_jalali": jalali.FormatDateTime(s.now())})
}
