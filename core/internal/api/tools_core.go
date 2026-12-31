package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/embedding"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

type toolError struct {
	Status  int
	Code    string
	Message string
}

func (e *toolError) Error() string { return e.Message }

func terr(status int, code, message string) error {
	return &toolError{Status: status, Code: code, Message: message}
}

// pendingRunEvent is an event produced while a tool call executes. It is
// buffered in the request context instead of being written to agent_events
// immediately, then returned with the tool envelope so the agent can place it
// in the run's logical trace. The agent streams the ordered trace back through
// /internal/tools/run-events while the run is processing, and the worker
// persists any missing tail at finalize (idempotent by run_seq).
type pendingRunEvent struct {
	Type     string          `json:"type"`
	ToolName string          `json:"tool_name,omitempty"`
	Payload  json.RawMessage `json:"payload"`
	At       time.Time       `json:"at"`
}

type runEventCollector struct {
	events []pendingRunEvent
}

func (c *runEventCollector) add(typ, tool string, raw []byte, at time.Time) {
	c.events = append(c.events, pendingRunEvent{Type: typ, ToolName: tool, Payload: raw, At: at})
}

type runEventCtxKey struct{}

func withRunEventCollector(ctx context.Context) context.Context {
	return context.WithValue(ctx, runEventCtxKey{}, &runEventCollector{})
}

func runEventCollectorFrom(ctx context.Context) *runEventCollector {
	c, _ := ctx.Value(runEventCtxKey{}).(*runEventCollector)
	return c
}

// writeToolEvents writes the tool envelope plus any run events buffered during
// the call, so the agent can preserve their logical order.
func (s *Server) writeToolEvents(w http.ResponseWriter, ctx context.Context, body map[string]any, status int) {
	if c := runEventCollectorFrom(ctx); c != nil && len(c.events) > 0 {
		body["events"] = c.events
	}
	writeJSON(w, status, body)
}

func claimsFrom(ctx context.Context) auth.ToolClaims {
	c, _ := ctx.Value(ctxToolClaim).(auth.ToolClaims)
	return c
}

func toolOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
}

func toolErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": apiError{Code: code, Message: message}})
}

func (s *Server) middlewareToolAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			toolErr(w, http.StatusUnauthorized, "unauthorized", "توکن ابزار ارسال نشده است")
			return
		}
		claims, err := auth.ParseToolToken(s.cfg.ToolTokenSecret, strings.TrimPrefix(h, "Bearer "), s.now())
		if err != nil {
			toolErr(w, http.StatusUnauthorized, "unauthorized", "توکن ابزار نامعتبر یا منقضی است")
			return
		}
		ctx := withRunEventCollector(r.Context())
		ctx = context.WithValue(ctx, ctxToolClaim, claims)
		// Live trace streaming is not a tool call: it must not consume the
		// per-run tool budget or trip the tenant rate limit.
		if r.URL.Path == "/internal/tools/run-events" {
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		// Rate limits: a per-run tool-call budget and a per-tenant per-minute cap.
		pipe := s.rdb.Pipeline()
		runKey := "fy:rl:run:" + claims.Rid
		runInc := pipe.Incr(ctx, runKey)
		pipe.Expire(ctx, runKey, time.Hour)
		tenantKey := fmt.Sprintf("fy:rl:tenant:%s:%d", claims.Bid, s.now().Unix()/60)
		tenantInc := pipe.Incr(ctx, tenantKey)
		pipe.Expire(ctx, tenantKey, 2*time.Minute)
		if _, err := pipe.Exec(ctx); err != nil {
			toolErr(w, http.StatusServiceUnavailable, "rate_limit_unavailable", "سرویس محدودیت نرخ در دسترس نیست")
			return
		}
		if runInc.Val() > int64(s.cfg.MaxToolCallsPerRun) || tenantInc.Val() > int64(s.cfg.ToolRateLimitPerMin) {
			s.logEvent(ctx, claims.Bid, claims.Cid, claims.Rid, "tool_rate_limited", "", map[string]any{
				"run_calls": runInc.Val(), "tenant_calls": tenantInc.Val(), "path": r.URL.Path,
			})
			s.metrics.toolCalls.WithLabelValues("rate_limit", "rejected").Inc()
			s.writeToolEvents(w, ctx, map[string]any{
				"ok":    false,
				"error": apiError{Code: "rate_limited", Message: "سقف فراخوانی ابزار برای این گفتگو پر شده است"},
			}, http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) logEvent(ctx context.Context, businessID, conversationID, runID, typ, tool string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte(`{}`)
	}
	at := s.now()
	if c := runEventCollectorFrom(ctx); c != nil {
		c.add(typ, tool, raw, at)
		return
	}
	s.insertAgentEvent(ctx, businessID, conversationID, runID, typ, tool, raw, at)
}

// logEventAt stores one event with an explicit timestamp. Used by the worker
// when flushing the agent's ordered trace so created_at reflects when each
// step actually happened.
func (s *Server) logEventAt(ctx context.Context, businessID, conversationID, runID, typ, tool string, payload any, at time.Time) {
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte(`{}`)
	}
	if at.IsZero() {
		at = s.now()
	}
	s.insertAgentEvent(ctx, businessID, conversationID, runID, typ, tool, raw, at)
}

func (s *Server) insertAgentEvent(ctx context.Context, businessID, conversationID, runID, typ, tool string, raw []byte, at time.Time) {
	var conv, run any
	if conversationID != "" {
		conv = conversationID
	}
	if runID != "" {
		run = runID
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO agent_events(business_id,conversation_id,run_id,type,tool_name,payload,created_at)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,$7)`, businessID, conv, run, typ, tool, string(raw), at); err != nil {
		s.log.Warn("failed to write agent event", "error", err.Error(), "type", typ)
	}
}

// logRunEventAt persists one ordered trace event at its logical position in
// the run (run_seq). It is idempotent: an event already streamed live by the
// agent (or already persisted by a previous finalize attempt) is left as-is.
func (s *Server) logRunEventAt(ctx context.Context, businessID, conversationID, runID, typ, tool string, payload any, at time.Time, seq int) {
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte(`{}`)
	}
	if at.IsZero() {
		at = s.now()
	}
	var conv, run any
	if conversationID != "" {
		conv = conversationID
	}
	if runID != "" {
		run = runID
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO agent_events(business_id,conversation_id,run_id,type,tool_name,payload,created_at,run_seq)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8)
		ON CONFLICT (run_id, run_seq) DO NOTHING`, businessID, conv, run, typ, tool, string(raw), at, seq); err != nil {
		s.log.Warn("failed to write agent event", "error", err.Error(), "type", typ)
	}
}

type streamRunEvent struct {
	Seq      int             `json:"seq"`
	Step     int             `json:"step,omitempty"`
	Type     string          `json:"type"`
	ToolName string          `json:"tool_name,omitempty"`
	Payload  json.RawMessage `json:"payload"`
	At       *time.Time      `json:"at,omitempty"`
}

type streamRunEventsRequest struct {
	Events []streamRunEvent `json:"events"`
}

const maxStreamedRunEvents = 200

// toolRunEvents receives incremental ordered run trace events from the agent
// while a run is processing, so live logs stream steps as they happen instead
// of waiting for finalize. Events are stored under the signed run claims and
// ordered by run_seq; finalize fills only the missing tail.
func (s *Server) toolRunEvents(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req streamRunEventsRequest
	if !decodeToolJSON(w, r, &req) {
		return
	}
	if len(req.Events) == 0 {
		toolOK(w, map[string]any{"stored": 0})
		return
	}
	if len(req.Events) > maxStreamedRunEvents {
		toolErr(w, http.StatusBadRequest, "bad_request", "too many run events")
		return
	}
	stored := 0
	lastAt := time.Time{}
	for _, ev := range req.Events {
		typ := strings.TrimSpace(ev.Type)
		if typ == "" || len(typ) > 80 || ev.Seq < 0 || ev.Seq > 10000 {
			continue
		}
		at := s.now()
		if ev.At != nil && !ev.At.IsZero() {
			at = *ev.At
		}
		if !lastAt.IsZero() && at.Before(lastAt) {
			at = lastAt
		}
		lastAt = at
		raw := ev.Payload
		if len(raw) == 0 || !json.Valid(raw) {
			raw = json.RawMessage(`{}`)
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
			payload = map[string]any{}
		}
		if _, ok := payload["step"]; !ok {
			payload["step"] = ev.Step
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			encoded = []byte(`{}`)
		}
		tag, err := s.pool.Exec(r.Context(), `
			INSERT INTO agent_events(business_id,conversation_id,run_id,type,tool_name,payload,created_at,run_seq)
			VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8)
			ON CONFLICT (run_id, run_seq) DO NOTHING`,
			c.Bid, c.Cid, c.Rid, typ, ev.ToolName, string(encoded), at, ev.Seq)
		if err != nil {
			s.log.Warn("failed to stream agent event", "error", err.Error(), "type", typ)
			toolErr(w, http.StatusInternalServerError, "internal_error", "ذخیره رویدادهای اجرا ناموفق بود")
			return
		}
		stored += int(tag.RowsAffected())
	}
	toolOK(w, map[string]any{"stored": stored})
}

func decodeToolJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		toolErr(w, http.StatusBadRequest, "bad_request", "آرگومان‌های ابزار نامعتبر است")
		return false
	}
	return true
}

// writeToolResult logs every tool invocation (with cached flag) and writes a
// consistent envelope to the agent.
func (s *Server) writeToolResult(w http.ResponseWriter, ctx context.Context, c auth.ToolClaims, tool string, args, data any, cached bool, start time.Time, err error) {
	payload := map[string]any{
		"arguments":   args,
		"cached":      cached,
		"duration_ms": time.Since(start).Milliseconds(),
	}
	if err != nil {
		payload["ok"] = false
		payload["error"] = err.Error()
		s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "tool_call", tool, payload)
		s.metrics.toolCalls.WithLabelValues(tool, "error").Inc()
		var te *toolError
		if errors.As(err, &te) {
			s.writeToolEvents(w, ctx, map[string]any{
				"ok":    false,
				"error": apiError{Code: te.Code, Message: te.Message},
			}, te.Status)
		} else {
			s.log.Error("tool internal error", "tool", tool, "error", err.Error())
			s.writeToolEvents(w, ctx, map[string]any{
				"ok":    false,
				"error": apiError{Code: "internal_error", Message: "خطای داخلی ابزار"},
			}, http.StatusInternalServerError)
		}
		return
	}
	payload["ok"] = true
	payload["result"] = data
	s.logEvent(ctx, c.Bid, c.Cid, c.Rid, "tool_call", tool, payload)
	s.metrics.toolCalls.WithLabelValues(tool, "ok").Inc()
	s.writeToolEvents(w, ctx, map[string]any{"ok": true, "data": data}, http.StatusOK)
}

// idempotent caches successful mutating tool results by (run, tool, args), so
// a retried agent run cannot add the same item, book the same slot or create a
// second order/payment link for the same call.
func (s *Server) idempotent(ctx context.Context, c auth.ToolClaims, tool string, req any, fn func() (any, error)) (any, bool, error) {
	raw, _ := json.Marshal(req)
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	var existing []byte
	err := s.pool.QueryRow(ctx, `SELECT result FROM tool_invocations WHERE business_id=$1 AND run_id=$2 AND tool_name=$3 AND request_hash=$4`,
		c.Bid, c.Rid, tool, hash).Scan(&existing)
	if err == nil {
		var v any
		if e := json.Unmarshal(existing, &v); e == nil {
			return v, true, nil
		}
	} else if !dbNotFound(err) {
		return nil, false, err
	}
	v, err := fn()
	if err != nil {
		return nil, false, err
	}
	rawRes, _ := json.Marshal(v)
	_, ierr := s.pool.Exec(ctx, `
		INSERT INTO tool_invocations(id,business_id,run_id,tool_name,request_hash,result)
		VALUES($1,$2,$3,$4,$5,$6::jsonb)
		ON CONFLICT (business_id,run_id,tool_name,request_hash) DO NOTHING`,
		uuid.NewString(), c.Bid, c.Rid, tool, hash, string(rawRes))
	if ierr != nil {
		return nil, false, ierr
	}
	if err := s.pool.QueryRow(ctx, `SELECT result FROM tool_invocations WHERE business_id=$1 AND run_id=$2 AND tool_name=$3 AND request_hash=$4`,
		c.Bid, c.Rid, tool, hash).Scan(&existing); err == nil {
		var ev any
		if e := json.Unmarshal(existing, &ev); e == nil {
			return ev, false, nil
		}
	}
	return v, false, nil
}

// --- shared DB helpers ------------------------------------------------------

type dbQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type toolCatalogItem struct {
	ID              string  `json:"id"`
	Kind            string  `json:"kind"`
	Name            string  `json:"name"`
	Description     string  `json:"description"`
	PriceToman      int64   `json:"price_toman"`
	PriceLabel      string  `json:"price_label"`
	Stock           *int    `json:"stock"`
	InStock         bool    `json:"in_stock"`
	DurationMinutes *int    `json:"duration_minutes,omitempty"`
	PhotoURL        string  `json:"photo_url,omitempty"`
	Similarity      float64 `json:"similarity,omitempty"`
}

func scanToolItem(row interface{ Scan(...any) error }) (toolCatalogItem, error) {
	var it toolCatalogItem
	err := row.Scan(&it.ID, &it.Kind, &it.Name, &it.Description, &it.PriceToman, &it.Stock, &it.DurationMinutes, &it.PhotoURL)
	if err != nil {
		return it, err
	}
	it.PriceLabel = jalali.FormatToman(it.PriceToman)
	it.InStock = it.Stock == nil || *it.Stock > 0
	return it, nil
}

func getOpenCartID(ctx context.Context, q dbQuerier, businessID, conversationID string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM carts WHERE business_id=$1 AND conversation_id=$2 AND status='open'`, businessID, conversationID).Scan(&id)
	if dbNotFound(err) {
		return "", nil
	}
	return id, err
}

func ensureOpenCart(ctx context.Context, tx pgx.Tx, businessID, conversationID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		INSERT INTO carts(id,business_id,conversation_id) VALUES($1,$2,$3)
		ON CONFLICT (conversation_id) WHERE status='open' DO NOTHING RETURNING id`,
		uuid.NewString(), businessID, conversationID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !dbNotFound(err) {
		return "", err
	}
	err = tx.QueryRow(ctx, `SELECT id FROM carts WHERE business_id=$1 AND conversation_id=$2 AND status='open'`, businessID, conversationID).Scan(&id)
	return id, err
}

type approvedDiscount struct {
	ID      string
	Percent int
	Found   bool
}

func getApprovedDiscount(ctx context.Context, q dbQuerier, businessID, conversationID string, forUpdate bool) (approvedDiscount, error) {
	sql := `SELECT id, requested_percent FROM discount_requests
		WHERE business_id=$1 AND conversation_id=$2 AND status='approved' AND applied_order_id IS NULL
		ORDER BY decided_at DESC NULLS LAST, created_at DESC LIMIT 1`
	if forUpdate {
		sql += ` FOR UPDATE`
	}
	var d approvedDiscount
	err := q.QueryRow(ctx, sql, businessID, conversationID).Scan(&d.ID, &d.Percent)
	if dbNotFound(err) {
		return approvedDiscount{}, nil
	}
	if err != nil {
		return d, err
	}
	d.Found = true
	return d, nil
}

type cartItemView struct {
	ItemID         string `json:"item_id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Quantity       int    `json:"quantity"`
	UnitPriceToman int64  `json:"unit_price_toman"`
	UnitPriceLabel string `json:"unit_price_label"`
	LineTotalToman int64  `json:"line_total_toman"`
	LineTotalLabel string `json:"line_total_label"`
	Stock          *int   `json:"stock"`
	InStock        bool   `json:"in_stock"`
	Active         bool   `json:"active"`
}

type cartView struct {
	CartID           string         `json:"cart_id,omitempty"`
	Items            []cartItemView `json:"items"`
	ItemCount        int            `json:"item_count"`
	SubtotalToman    int64          `json:"subtotal_toman"`
	SubtotalLabel    string         `json:"subtotal_label"`
	DiscountPercent  int            `json:"discount_percent"`
	DiscountToman    int64          `json:"discount_toman"`
	DiscountLabel    string         `json:"discount_label"`
	TotalToman       int64          `json:"total_toman"`
	TotalLabel       string         `json:"total_label"`
	ApprovedDiscount bool           `json:"approved_discount"`
}

func emptyCartView() cartView {
	return cartView{Items: []cartItemView{}, SubtotalLabel: jalali.FormatToman(0), DiscountLabel: jalali.FormatToman(0), TotalLabel: jalali.FormatToman(0)}
}

func (s *Server) buildCartView(ctx context.Context, q dbQuerier, businessID, conversationID string) (cartView, error) {
	view := emptyCartView()
	cartID, err := getOpenCartID(ctx, q, businessID, conversationID)
	if err != nil {
		return view, err
	}
	if cartID == "" {
		return view, nil
	}
	view.CartID = cartID
	rows, err := q.Query(ctx, `
		SELECT ci.catalog_item_id, c.name, c.kind, c.price_toman, c.stock, c.active, ci.quantity
		FROM cart_items ci
		JOIN catalog_items c ON c.id=ci.catalog_item_id AND c.business_id=ci.business_id
		WHERE ci.cart_id=$1 AND ci.business_id=$2
		ORDER BY ci.created_at`, cartID, businessID)
	if err != nil {
		return view, err
	}
	defer rows.Close()
	for rows.Next() {
		var it cartItemView
		if err := rows.Scan(&it.ItemID, &it.Name, &it.Kind, &it.UnitPriceToman, &it.Stock, &it.Active, &it.Quantity); err != nil {
			return view, err
		}
		it.UnitPriceLabel = jalali.FormatToman(it.UnitPriceToman)
		it.LineTotalToman = it.UnitPriceToman * int64(it.Quantity)
		it.LineTotalLabel = jalali.FormatToman(it.LineTotalToman)
		it.InStock = it.Stock == nil || *it.Stock >= it.Quantity
		view.Items = append(view.Items, it)
		view.ItemCount += it.Quantity
		view.SubtotalToman += it.LineTotalToman
	}
	if err := rows.Err(); err != nil {
		return view, err
	}
	d, err := getApprovedDiscount(ctx, q, businessID, conversationID, false)
	if err != nil {
		return view, err
	}
	if d.Found && view.SubtotalToman > 0 {
		view.DiscountPercent = d.Percent
		view.DiscountToman = view.SubtotalToman * int64(d.Percent) / 100
		view.ApprovedDiscount = true
	}
	view.SubtotalLabel = jalali.FormatToman(view.SubtotalToman)
	view.DiscountLabel = jalali.FormatToman(view.DiscountToman)
	view.TotalToman = view.SubtotalToman - view.DiscountToman
	view.TotalLabel = jalali.FormatToman(view.TotalToman)
	return view, nil
}

// --- tool handlers: business + catalog + cart -------------------------------

func (s *Server) toolBusinessInfo(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	start := s.now()
	data, err := func() (any, error) {
		st, err := s.loadSettings(r.Context(), c.Bid)
		if err != nil {
			return nil, err
		}
		var businessName string
		if err := s.pool.QueryRow(r.Context(), `SELECT name FROM businesses WHERE id=$1`, c.Bid).Scan(&businessName); err != nil {
			return nil, err
		}
		var wh map[string]*workingDay
		_ = json.Unmarshal(st.WorkingHours, &wh)
		var replies []cannedReply
		_ = json.Unmarshal(st.CannedReplies, &replies)
		now := s.now().In(jalali.Tehran())
		return map[string]any{
			"business_name":        businessName,
			"tone":                 st.Tone,
			"discount_cap_percent": st.DiscountCapPercent,
			"working_hours":        wh,
			"delivery_policy":      st.DeliveryPolicy,
			"language":             st.Language,
			"canned_replies":       replies,
			"now_iso":              now.Format(time.RFC3339),
			"today_iso":            now.Format("2006-01-02"),
			"jalali_now":           jalali.FormatDateTime(now),
			"jalali_date":          jalali.FormatNumeric(now),
			"weekday":              jalali.WeekdayName(now),
		}, nil
	}()
	s.writeToolResult(w, r.Context(), c, "get_business_info", map[string]any{}, data, false, start, err)
}

func (s *Server) toolCatalogSearch(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		Query string `json:"query"`
		Kind  string `json:"kind"`
		Limit int    `json:"limit"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if len([]rune(req.Query)) > 200 {
		req.Query = string([]rune(req.Query)[:200])
	}
	if req.Kind != "" && req.Kind != "product" && req.Kind != "service" {
		toolErr(w, http.StatusBadRequest, "bad_request", "kind باید product یا service باشد")
		return
	}
	if req.Limit <= 0 {
		req.Limit = 5
	}
	if req.Limit > 10 {
		req.Limit = 10
	}
	start := s.now()
	data, err := func() (any, error) {
		vec := embedding.VectorLiteral(embedding.Embed(req.Query))
		rows, err := s.pool.Query(r.Context(), `
			SELECT id,kind,name,description,price_toman,stock,duration_minutes,photo_url, 1 - (embedding <=> $2::vector) AS similarity
			FROM catalog_items
			WHERE business_id=$1 AND active=true AND ($3='' OR kind=$3)
			ORDER BY embedding <=> $2::vector, updated_at DESC
			LIMIT $4`, c.Bid, vec, req.Kind, req.Limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []toolCatalogItem{}
		for rows.Next() {
			var it toolCatalogItem
			if err := rows.Scan(&it.ID, &it.Kind, &it.Name, &it.Description, &it.PriceToman, &it.Stock, &it.DurationMinutes, &it.PhotoURL, &it.Similarity); err != nil {
				return nil, err
			}
			it.PriceLabel = jalali.FormatToman(it.PriceToman)
			it.InStock = it.Stock == nil || *it.Stock > 0
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return map[string]any{"items": items, "count": len(items), "query": req.Query}, nil
	}()
	s.writeToolResult(w, r.Context(), c, "search_catalog", req, data, false, start, err)
}

func (s *Server) toolCatalogGet(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		ItemID string `json:"item_id"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, err := func() (any, error) {
		if _, err := uuid.Parse(req.ItemID); err != nil {
			return nil, terr(http.StatusBadRequest, "bad_request", "شناسه محصول نامعتبر است")
		}
		it, err := scanToolItem(s.pool.QueryRow(r.Context(), `
			SELECT id,kind,name,description,price_toman,stock,duration_minutes,photo_url
			FROM catalog_items WHERE id=$1 AND business_id=$2 AND active=true`, req.ItemID, c.Bid))
		if dbNotFound(err) {
			return nil, terr(http.StatusNotFound, "item_not_found", "این محصول یا خدمت در کاتالوگ فعال فروشگاه وجود ندارد")
		}
		if err != nil {
			return nil, err
		}
		return it, nil
	}()
	s.writeToolResult(w, r.Context(), c, "get_catalog_item", req, data, false, start, err)
}

func (s *Server) toolGetCart(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	start := s.now()
	data, err := s.buildCartView(r.Context(), s.pool, c.Bid, c.Cid)
	s.writeToolResult(w, r.Context(), c, "get_cart", map[string]any{}, data, false, start, err)
}

func (s *Server) toolCartAdd(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		ItemID   string `json:"item_id"`
		Quantity int    `json:"quantity"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "add_to_cart", req, func() (any, error) {
		if _, err := uuid.Parse(req.ItemID); err != nil {
			return nil, terr(http.StatusBadRequest, "bad_request", "شناسه محصول نامعتبر است")
		}
		if req.Quantity < 1 || req.Quantity > 100 {
			return nil, terr(http.StatusBadRequest, "bad_request", "تعداد باید بین ۱ تا ۱۰۰ باشد")
		}
		ctx := r.Context()
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		var kind, name string
		var stock *int
		var active bool
		err = tx.QueryRow(ctx, `SELECT kind,name,stock,active FROM catalog_items WHERE id=$1 AND business_id=$2 FOR UPDATE`, req.ItemID, c.Bid).Scan(&kind, &name, &stock, &active)
		if dbNotFound(err) {
			return nil, terr(http.StatusNotFound, "item_not_found", "این محصول در کاتالوگ فروشگاه وجود ندارد")
		}
		if err != nil {
			return nil, err
		}
		if !active || kind != "product" || stock == nil {
			return map[string]any{"added": false, "reason": "not_purchasable", "item_id": req.ItemID, "name": name, "message": "این مورد قابل افزودن به سبد خرید نیست."}, nil
		}
		var existing int
		_ = tx.QueryRow(ctx, `
			SELECT ci.quantity FROM cart_items ci JOIN carts ca ON ca.id=ci.cart_id
			WHERE ca.business_id=$1 AND ca.conversation_id=$2 AND ca.status='open' AND ci.catalog_item_id=$3`,
			c.Bid, c.Cid, req.ItemID).Scan(&existing)
		newQty := existing + req.Quantity
		if *stock <= 0 || newQty > *stock || newQty > 100 {
			return map[string]any{
				"added": false, "reason": "insufficient_stock", "item_id": req.ItemID, "name": name,
				"available_stock": *stock, "in_cart": existing, "requested_quantity": req.Quantity,
				"message": "موجودی کافی برای این تعداد وجود ندارد.",
			}, nil
		}
		cartID, err := ensureOpenCart(ctx, tx, c.Bid, c.Cid)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO cart_items(id,business_id,cart_id,catalog_item_id,quantity) VALUES($1,$2,$3,$4,$5)
			ON CONFLICT (cart_id,catalog_item_id) DO UPDATE SET quantity=EXCLUDED.quantity`,
			uuid.NewString(), c.Bid, cartID, req.ItemID, newQty); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE carts SET updated_at=now() WHERE id=$1 AND business_id=$2`, cartID, c.Bid); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		view, err := s.buildCartView(ctx, s.pool, c.Bid, c.Cid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"added": true, "item_id": req.ItemID, "name": name, "quantity_added": req.Quantity, "cart": view}, nil
	})
	s.writeToolResult(w, r.Context(), c, "add_to_cart", req, data, cached, start, err)
}

func (s *Server) toolCartRemove(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	var req struct {
		ItemID string `json:"item_id"`
	}
	if !decodeToolJSON(w, r, &req) {
		return
	}
	start := s.now()
	data, cached, err := s.idempotent(r.Context(), c, "remove_from_cart", req, func() (any, error) {
		ctx := r.Context()
		removed := false
		cartID, err := getOpenCartID(ctx, s.pool, c.Bid, c.Cid)
		if err != nil {
			return nil, err
		}
		if cartID != "" {
			tag, err := s.pool.Exec(ctx, `DELETE FROM cart_items WHERE business_id=$1 AND cart_id=$2 AND catalog_item_id=$3`, c.Bid, cartID, req.ItemID)
			if err != nil {
				return nil, err
			}
			removed = tag.RowsAffected() > 0
		}
		view, err := s.buildCartView(ctx, s.pool, c.Bid, c.Cid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"removed": removed, "cart": view}, nil
	})
	s.writeToolResult(w, r.Context(), c, "remove_from_cart", req, data, cached, start, err)
}
