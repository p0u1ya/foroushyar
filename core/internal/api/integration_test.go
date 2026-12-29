//go:build integration

// Integration tests that exercise the real HTTP server against a real
// PostgreSQL (with pgvector) and Redis. They are compiled only with the
// `integration` build tag and are skipped unless TEST_DATABASE_URL is set:
//
//	TEST_DATABASE_URL=postgres://foroushyar:foroushyar@localhost:5432/foroushyar?sslmode=disable \
//	  go test -tags=integration ./internal/api/ -run TestIntegration -v
//
// CI runs them against a pgvector service container; Redis is replaced by
// miniredis because the core only needs streams, counters and plain keys.
package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/foroushyar/foroushyar/core/internal/api"
	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/config"
	"github.com/foroushyar/foroushyar/core/internal/db"
)

const (
	testJWTSecret   = "integration-test-jwt-secret-0123456789"
	testToolSecret  = "integration-test-tool-secret-0123456789"
	testCredsKey    = "integration-test-credentials-key-0123456789"
	testInternalTok = "integration-test-internal-token"
)

type testEnv struct {
	t    *testing.T
	base string
	cfg  config.Config
	pool *pgxpool.Pool
}

func setup(t *testing.T) *testEnv {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping integration tests")
	}
	ctx := context.Background()

	// The Postgres container can answer pg_isready on its init-time socket
	// before it accepts TCP connections, so retry the connection briefly.
	var pool *pgxpool.Pool
	var err error
	for attempt := 0; attempt < 60; attempt++ {
		pool, err = db.Connect(ctx, dsn)
		if err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := config.Config{
		Env:                   "test",
		DatabaseURL:           dsn,
		RedisURL:              "redis://" + mr.Addr(),
		JWTSecret:             testJWTSecret,
		ToolTokenSecret:       testToolSecret,
		CredentialsKey:        testCredsKey,
		PublicBaseURL:         "http://core.test",
		PanelBaseURL:          "http://panel.test",
		AgentServiceURL:       "http://127.0.0.1:1", // never called: workers are not started
		InternalAPIToken:      testInternalTok,
		PaymentProvider:       "test",
		TelegramAPIBase:       "http://127.0.0.1:1",
		TelegramValidate:      false,
		CORSOrigins:           []string{"http://panel.test"},
		MaxToolCallsPerRun:    50,
		ToolRateLimitPerMin:   500,
		AgentTimeout:          2 * time.Second,
		WorkerConcurrency:     1,
		FollowUpInterval:      time.Hour,
		MaxAgentHistory:       20,
		AccessTokenTTL:        time.Hour,
		ToolTokenTTL:          time.Minute,
		PublicRateLimitPerMin: 200,
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := api.New(cfg, pool, rdb, log)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &testEnv{t: t, base: ts.URL, cfg: cfg, pool: pool}
}

// --- tiny HTTP helpers ------------------------------------------------------

func (e *testEnv) do(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.base+path, rdr)
	if err != nil {
		e.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			e.t.Fatalf("%s %s: response is not a JSON object: %s", method, path, string(raw))
		}
	}
	return resp.StatusCode, out
}

func (e *testEnv) mustStatus(got, want int, what string, body map[string]any) {
	e.t.Helper()
	if got != want {
		e.t.Fatalf("%s: status %d, want %d (body: %v)", what, got, want, body)
	}
}

type business struct {
	token      string
	userID     string
	businessID string
	name       string
}

func (e *testEnv) signup(businessName string) business {
	e.t.Helper()
	email := fmt.Sprintf("owner-%s@example.test", auth.RandomToken(6))
	status, body := e.do(http.MethodPost, "/api/auth/signup", "", map[string]any{
		"business_name": businessName,
		"name":          "مالک " + businessName,
		"email":         email,
		"password":      "Secret123!",
	})
	e.mustStatus(status, http.StatusCreated, "signup", body)
	user := obj(body, "user")
	biz := obj(body, "business")
	if str(body, "token") == "" || str(user, "id") == "" || str(biz, "id") == "" {
		e.t.Fatalf("signup returned an incomplete session: %v", body)
	}
	return business{token: str(body, "token"), userID: str(user, "id"), businessID: str(biz, "id"), name: businessName}
}

func (e *testEnv) createCatalogItem(b business, payload map[string]any) string {
	e.t.Helper()
	status, body := e.do(http.MethodPost, "/api/catalog", b.token, payload)
	e.mustStatus(status, http.StatusCreated, "create catalog item", body)
	id := str(body, "id")
	if id == "" {
		e.t.Fatalf("catalog create returned no id: %v", body)
	}
	return id
}

// createWebChannel creates an additional web-chat channel (signup already
// creates one default channel per business) and returns its id and public key.
func (e *testEnv) createWebChannel(b business) (id, key string) {
	e.t.Helper()
	status, body := e.do(http.MethodPost, "/api/channels/web", b.token, map[string]any{"name": "وب‌سایت"})
	e.mustStatus(status, http.StatusCreated, "create web channel", body)
	key = str(body, "public_key")
	id = str(body, "id")
	if key == "" || id == "" {
		e.t.Fatalf("web channel returned no id/public key: %v", body)
	}
	return id, key
}

// webchatVisitor starts a conversation through the public web chat and returns
// the conversation id (needed by tool tokens, which are scoped to a conversation).
func (e *testEnv) webchatVisitor(key string) string {
	e.t.Helper()
	status, body := e.do(http.MethodPost, "/api/public/webchat/"+key+"/messages", "", map[string]any{
		"session_id":        "sess-" + auth.RandomToken(8),
		"text":              "سلام، قیمت محصولاتتان چنده؟",
		"client_message_id": "msg-" + auth.RandomToken(8),
	})
	e.mustStatus(status, http.StatusAccepted, "webchat send", body)
	convID := str(body, "conversation_id")
	if convID == "" {
		e.t.Fatalf("webchat send returned no conversation id: %v", body)
	}
	return convID
}

func (e *testEnv) toolToken(b business, conversationID, runID string) string {
	e.t.Helper()
	tok, err := auth.SignToolToken(testToolSecret, auth.ToolClaims{Bid: b.businessID, Cid: conversationID, Rid: runID}, time.Minute, time.Now())
	if err != nil {
		e.t.Fatalf("sign tool token: %v", err)
	}
	return tok
}

// newRun mirrors what the worker does before minting a tool token: it stores
// an inbound message and creates an agent_runs row (tool_invocations.run_id
// references agent_runs, so mutating tools need a real run).
func (e *testEnv) newRun(b business, conversationID string) string {
	e.t.Helper()
	ctx := context.Background()
	msgID, runID := uuid.NewString(), uuid.NewString()
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO messages(id,business_id,conversation_id,direction,sender,content)
		VALUES($1,$2,$3,'inbound','customer','پیام آزمایشی برای اجرای عامل')`,
		msgID, b.businessID, conversationID); err != nil {
		e.t.Fatalf("insert inbound message for run: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO agent_runs(id,business_id,conversation_id,inbound_message_id,status)
		VALUES($1,$2,$3,$4,'processing')`,
		runID, b.businessID, conversationID, msgID); err != nil {
		e.t.Fatalf("insert agent run: %v", err)
	}
	return runID
}

func (e *testEnv) openAllWeek(b business) {
	e.t.Helper()
	status, body := e.do(http.MethodGet, "/api/settings", b.token, nil)
	e.mustStatus(status, http.StatusOK, "get settings", body)
	settings := obj(body, "settings")
	days := map[string]any{}
	for _, k := range []string{"sat", "sun", "mon", "tue", "wed", "thu", "fri"} {
		days[k] = map[string]any{"open": "10:00", "close": "22:00"}
	}
	payload := map[string]any{
		"tone":                   "friendly",
		"discount_cap_percent":   settings["discount_cap_percent"],
		"working_hours":          days,
		"delivery_policy":        "ارسال با پیک ۱ تا ۲ روز کاری.",
		"canned_replies":         []any{},
		"follow_up_enabled":      false,
		"follow_up_delay_hours":  24,
		"follow_up_max_attempts": 2,
		"follow_up_max_per_24h":  2,
		"language":               "fa",
	}
	status, body = e.do(http.MethodPut, "/api/settings", b.token, payload)
	e.mustStatus(status, http.StatusOK, "update settings", body)
}

// --- response accessors -----------------------------------------------------

func str(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func num(m map[string]any, key string) int {
	v, _ := m[key].(float64)
	return int(v)
}

func obj(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	if v == nil {
		return map[string]any{}
	}
	return v
}

func list(m map[string]any, key string) []any {
	v, _ := m[key].([]any)
	return v
}

func errCode(m map[string]any) string {
	return str(obj(m, "error"), "code")
}

// --- tests ------------------------------------------------------------------

// TestIntegrationCrossTenantIsolation creates two businesses and checks that
// none of the owner endpoints ever exposes or mutates the other tenant's data.
func TestIntegrationCrossTenantIsolation(t *testing.T) {
	e := setup(t)
	a := e.signup("کلینیک آرام")
	b := e.signup("فروشگاه دوم")

	productA := e.createCatalogItem(a, map[string]any{
		"kind": "product", "name": "کرم آبرسان صورت", "description": "آبرسان", "price_toman": 285000,
		"stock": 12, "duration_minutes": nil, "photo_url": "", "active": true,
	})
	serviceA := e.createCatalogItem(a, map[string]any{
		"kind": "service", "name": "پاکسازی صورت", "description": "پاکسازی", "price_toman": 450000,
		"stock": nil, "duration_minutes": 45, "photo_url": "", "active": true,
	})
	_ = serviceA

	// B sees an empty catalog and cannot touch A's items by id.
	status, body := e.do(http.MethodGet, "/api/catalog", b.token, nil)
	e.mustStatus(status, http.StatusOK, "B list catalog", body)
	if got := len(list(body, "items")); got != 0 {
		t.Fatalf("tenant B sees %d catalog items, want 0", got)
	}
	status, body = e.do(http.MethodPut, "/api/catalog/"+productA, b.token, map[string]any{
		"kind": "product", "name": "هک", "description": "", "price_toman": 1, "stock": 1, "active": true,
	})
	e.mustStatus(status, http.StatusNotFound, "B update A's item", body)
	status, body = e.do(http.MethodDelete, "/api/catalog/"+productA, b.token, nil)
	e.mustStatus(status, http.StatusNotFound, "B delete A's item", body)

	// A's item is untouched after B's attempts.
	status, body = e.do(http.MethodGet, "/api/catalog", a.token, nil)
	e.mustStatus(status, http.StatusOK, "A list catalog", body)
	if got := len(list(body, "items")); got != 2 {
		t.Fatalf("tenant A sees %d catalog items, want 2", got)
	}

	// B adds its own product; the two catalogs stay disjoint.
	e.createCatalogItem(b, map[string]any{
		"kind": "product", "name": "محصول ب", "description": "", "price_toman": 100000, "stock": 3, "active": true,
	})
	status, body = e.do(http.MethodGet, "/api/catalog", a.token, nil)
	e.mustStatus(status, http.StatusOK, "A list catalog again", body)
	for _, raw := range list(body, "items") {
		item, _ := raw.(map[string]any)
		if str(item, "name") == "محصول ب" {
			t.Fatalf("tenant A's catalog contains tenant B's item: %v", item)
		}
	}
	if got := len(list(body, "items")); got != 2 {
		t.Fatalf("tenant A sees %d catalog items after B added one, want 2", got)
	}

	// A gets an extra web channel and a visitor starts a conversation on it.
	channelAID, keyA := e.createWebChannel(a)
	convA := e.webchatVisitor(keyA)

	// B has no conversations, no runs, no logs, no foreign channels and no reports.
	status, body = e.do(http.MethodGet, "/api/conversations", b.token, nil)
	e.mustStatus(status, http.StatusOK, "B list conversations", body)
	if got := len(list(body, "conversations")); got != 0 {
		t.Fatalf("tenant B sees %d conversations, want 0", got)
	}
	status, body = e.do(http.MethodGet, "/api/conversations/"+convA, b.token, nil)
	e.mustStatus(status, http.StatusNotFound, "B read A's conversation", body)
	status, body = e.do(http.MethodPost, "/api/conversations/"+convA+"/messages", b.token, map[string]any{"text": "سلام از طرف ب"})
	e.mustStatus(status, http.StatusNotFound, "B post into A's conversation", body)
	status, body = e.do(http.MethodPatch, "/api/conversations/"+convA, b.token, map[string]any{"stage": "lost"})
	e.mustStatus(status, http.StatusNotFound, "B patch A's conversation", body)

	status, body = e.do(http.MethodGet, "/api/settings", b.token, nil)
	e.mustStatus(status, http.StatusOK, "B get settings", body)
	for _, raw := range list(body, "channels") {
		if str(raw.(map[string]any), "id") == channelAID {
			t.Fatalf("tenant B's settings expose tenant A's channel %s", channelAID)
		}
	}
	status, body = e.do(http.MethodGet, "/api/settings", a.token, nil)
	e.mustStatus(status, http.StatusOK, "A get settings", body)
	ownsChannel := false
	for _, raw := range list(body, "channels") {
		if str(raw.(map[string]any), "id") == channelAID {
			ownsChannel = true
		}
	}
	if !ownsChannel {
		t.Fatalf("tenant A's own channel %s is missing from its settings", channelAID)
	}
	status, body = e.do(http.MethodDelete, "/api/channels/"+channelAID, b.token, nil)
	e.mustStatus(status, http.StatusNotFound, "B disable A's channel", body)

	for _, path := range []string{"/api/agent-runs", "/api/agent-logs", "/api/discount-requests"} {
		status, body = e.do(http.MethodGet, path, b.token, nil)
		e.mustStatus(status, http.StatusOK, "B get "+path, body)
		for _, k := range []string{"runs", "events", "requests"} {
			if items, ok := body[k]; ok {
				if arr, _ := items.([]any); len(arr) != 0 {
					t.Fatalf("tenant B sees %d entries on %s, want 0", len(arr), path)
				}
			}
		}
	}
	status, body = e.do(http.MethodGet, "/api/reports/overview", b.token, nil)
	e.mustStatus(status, http.StatusOK, "B reports", body)
	if num(body, "total_conversations") != 0 || num(body, "orders_total") != 0 {
		t.Fatalf("tenant B's report includes foreign activity: %v", body)
	}

	// A still sees its own conversation intact (B's patch did not apply).
	status, body = e.do(http.MethodGet, "/api/conversations/"+convA, a.token, nil)
	e.mustStatus(status, http.StatusOK, "A read own conversation", body)
	conv := obj(body, "conversation")
	if str(conv, "stage") == "lost" {
		t.Fatalf("tenant B's patch changed tenant A's conversation stage")
	}
	status, body = e.do(http.MethodGet, "/api/reports/overview", a.token, nil)
	e.mustStatus(status, http.StatusOK, "A reports", body)
	if num(body, "total_conversations") != 1 {
		t.Fatalf("tenant A reports %d conversations, want 1", num(body, "total_conversations"))
	}

	// A's own me/business is different from B's.
	_, meA := e.do(http.MethodGet, "/api/me", a.token, nil)
	_, meB := e.do(http.MethodGet, "/api/me", b.token, nil)
	if str(obj(meA, "business"), "id") == str(obj(meB, "business"), "id") {
		t.Fatalf("two signups returned the same business id")
	}
}

// TestIntegrationToolAPITenantScoping checks that the internal tool API only
// accepts valid, unexpired tool tokens and that a tool token can only ever see
// the tenant it was minted for.
func TestIntegrationToolAPITenantScoping(t *testing.T) {
	e := setup(t)
	a := e.signup("کلینیک آرام")
	b := e.signup("فروشگاه دوم")

	e.createCatalogItem(a, map[string]any{
		"kind": "product", "name": "کرم آبرسان صورت", "description": "آبرسان", "price_toman": 285000, "stock": 12, "active": true,
	})
	itemB := e.createCatalogItem(b, map[string]any{
		"kind": "product", "name": "رژ لب مات", "description": "رژ", "price_toman": 195000, "stock": 0, "active": true,
	})

	// Missing, forged, expired and wrong-type credentials are rejected.
	searchBody := map[string]any{"query": "", "kind": "", "limit": 10}
	status, body := e.do(http.MethodPost, "/internal/tools/catalog/search", "", searchBody)
	e.mustStatus(status, http.StatusUnauthorized, "tool call without token", body)
	if body["ok"] != false || errCode(body) != "unauthorized" {
		t.Fatalf("expected unauthorized envelope, got %v", body)
	}

	forged, err := auth.SignToolToken("some-other-secret-0123456789abcdef", auth.ToolClaims{Bid: a.businessID, Cid: "c", Rid: "r"}, time.Minute, time.Now())
	if err != nil {
		t.Fatalf("sign forged token: %v", err)
	}
	status, body = e.do(http.MethodPost, "/internal/tools/catalog/search", forged, searchBody)
	e.mustStatus(status, http.StatusUnauthorized, "tool call with forged token", body)

	expired, err := auth.SignToolToken(testToolSecret, auth.ToolClaims{Bid: a.businessID, Cid: "c", Rid: "r"}, time.Minute, time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}
	status, body = e.do(http.MethodPost, "/internal/tools/catalog/search", expired, searchBody)
	e.mustStatus(status, http.StatusUnauthorized, "tool call with expired token", body)

	status, body = e.do(http.MethodPost, "/internal/tools/catalog/search", a.token, searchBody)
	e.mustStatus(status, http.StatusUnauthorized, "tool call with a user access token", body)

	// A's tool token only sees A's catalog.
	tokenA := e.toolToken(a, "conv-a", "run-a")
	status, body = e.do(http.MethodPost, "/internal/tools/catalog/search", tokenA, searchBody)
	e.mustStatus(status, http.StatusOK, "A tool search", body)
	if body["ok"] != true {
		t.Fatalf("expected ok envelope, got %v", body)
	}
	items := list(obj(body, "data"), "items")
	if len(items) != 1 || str(items[0].(map[string]any), "name") != "کرم آبرسان صورت" {
		t.Fatalf("A's tool search returned %v, want only A's product", items)
	}

	// B's tool token only sees B's catalog.
	tokenB := e.toolToken(b, "conv-b", "run-b")
	status, body = e.do(http.MethodPost, "/internal/tools/catalog/search", tokenB, searchBody)
	e.mustStatus(status, http.StatusOK, "B tool search", body)
	items = list(obj(body, "data"), "items")
	if len(items) != 1 || str(items[0].(map[string]any), "name") != "رژ لب مات" {
		t.Fatalf("B's tool search returned %v, want only B's product", items)
	}

	// A's tool token cannot fetch B's item by id: the tool answers 404 with
	// the item_not_found envelope (never a hint that the id exists elsewhere).
	status, body = e.do(http.MethodPost, "/internal/tools/catalog/get", tokenA, map[string]any{"item_id": itemB})
	e.mustStatus(status, http.StatusNotFound, "A get B's item", body)
	if body["ok"] != false || errCode(body) != "item_not_found" {
		t.Fatalf("cross-tenant catalog/get must fail with item_not_found, got %v", body)
	}

	// Business info is scoped to the token's tenant.
	status, body = e.do(http.MethodGet, "/internal/tools/business-info", tokenA, nil)
	e.mustStatus(status, http.StatusOK, "A business info", body)
	if got := str(obj(body, "data"), "business_name"); got != a.name {
		t.Fatalf("A business-info returned %q, want %q", got, a.name)
	}
	status, body = e.do(http.MethodGet, "/internal/tools/business-info", tokenB, nil)
	e.mustStatus(status, http.StatusOK, "B business info", body)
	if got := str(obj(body, "data"), "business_name"); got != b.name {
		t.Fatalf("B business-info returned %q, want %q", got, b.name)
	}
}

// TestIntegrationBookingIsIdempotentAndConflictSafe books a real slot through
// the tool API: a replayed call with the same run id returns the same
// appointment (idempotency), a different run gets slot_unavailable, and two
// concurrent runs racing for one slot produce exactly one appointment.
func TestIntegrationBookingIsIdempotentAndConflictSafe(t *testing.T) {
	e := setup(t)
	a := e.signup("کلینیک آرام")
	e.openAllWeek(a)
	serviceID := e.createCatalogItem(a, map[string]any{
		"kind": "service", "name": "پاکسازی صورت", "description": "پاکسازی", "price_toman": 450000, "duration_minutes": 45, "active": true,
	})
	_, key := e.createWebChannel(a)
	convID := e.webchatVisitor(key)

	tehran, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Fatalf("load Tehran timezone: %v", err)
	}
	date := time.Now().In(tehran).AddDate(0, 0, 3).Format("2006-01-02")

	token := e.toolToken(a, convID, e.newRun(a, convID))
	status, body := e.do(http.MethodPost, "/internal/tools/availability/check", token, map[string]any{"service_id": serviceID, "date": date})
	e.mustStatus(status, http.StatusOK, "availability check", body)
	if body["ok"] != true {
		t.Fatalf("availability check failed: %v", body)
	}
	slots := list(obj(body, "data"), "slots")
	if len(slots) < 3 {
		t.Fatalf("expected several open slots on %s, got %v", date, slots)
	}
	firstSlot := str(slots[0].(map[string]any), "start_iso")
	thirdSlot := str(slots[2].(map[string]any), "start_iso")

	// First booking succeeds.
	run1 := e.newRun(a, convID)
	token1 := e.toolToken(a, convID, run1)
	status, body = e.do(http.MethodPost, "/internal/tools/appointments", token1, map[string]any{"service_id": serviceID, "start_iso": firstSlot})
	e.mustStatus(status, http.StatusOK, "first booking", body)
	if obj(body, "data")["booked"] != true {
		t.Fatalf("first booking should succeed: %v", body)
	}
	apptID := str(obj(body, "data"), "appointment_id")

	// Replaying the same call in the same run returns the cached appointment.
	status, body = e.do(http.MethodPost, "/internal/tools/appointments", token1, map[string]any{"service_id": serviceID, "start_iso": firstSlot})
	e.mustStatus(status, http.StatusOK, "replayed booking", body)
	if obj(body, "data")["booked"] != true || str(obj(body, "data"), "appointment_id") != apptID {
		t.Fatalf("replayed booking should return the same appointment %s, got %v", apptID, body)
	}

	// A different run asking for the same slot is rejected as unavailable.
	run2 := e.toolToken(a, convID, e.newRun(a, convID))
	status, body = e.do(http.MethodPost, "/internal/tools/appointments", run2, map[string]any{"service_id": serviceID, "start_iso": firstSlot})
	e.mustStatus(status, http.StatusOK, "conflicting booking", body)
	if obj(body, "data")["booked"] != false || str(obj(body, "data"), "reason") != "slot_unavailable" {
		t.Fatalf("second booking for the same slot must be slot_unavailable, got %v", body)
	}

	// The taken slot is no longer offered by availability/check.
	availTok := e.toolToken(a, convID, e.newRun(a, convID))
	status, body = e.do(http.MethodPost, "/internal/tools/availability/check", availTok, map[string]any{"service_id": serviceID, "date": date})
	e.mustStatus(status, http.StatusOK, "availability after booking", body)
	for _, raw := range list(obj(body, "data"), "slots") {
		if str(raw.(map[string]any), "start_iso") == firstSlot {
			t.Fatalf("booked slot %s is still offered by availability/check", firstSlot)
		}
	}

	// Two runs racing for the same free slot: exactly one may win.
	raceTokens := []string{
		e.toolToken(a, convID, e.newRun(a, convID)),
		e.toolToken(a, convID, e.newRun(a, convID)),
	}
	var wg sync.WaitGroup
	results := make([]map[string]any, len(raceTokens))
	for i, tok := range raceTokens {
		wg.Add(1)
		go func(i int, tok string) {
			defer wg.Done()
			st, bd := e.do(http.MethodPost, "/internal/tools/appointments", tok, map[string]any{"service_id": serviceID, "start_iso": thirdSlot})
			if st != http.StatusOK {
				t.Errorf("race booking %d: status %d body %v", i, st, bd)
				return
			}
			results[i] = bd
		}(i, tok)
	}
	wg.Wait()
	winners := 0
	for _, r := range results {
		if r != nil && obj(r, "data")["booked"] == true {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("exactly one concurrent booking may win, got %d (results: %v)", winners, results)
	}
}

// TestIntegrationWebchatIsIdempotent replays a visitor message with the same
// client_message_id and checks that only one inbound message and one
// conversation are stored.
func TestIntegrationWebchatIsIdempotent(t *testing.T) {
	e := setup(t)
	a := e.signup("کلینیک آرام")
	_, key := e.createWebChannel(a)

	session := "sess-" + auth.RandomToken(8)
	clientID := "msg-" + auth.RandomToken(8)
	payload := map[string]any{"session_id": session, "text": "سلام، قیمت کرم آبرسان چنده؟", "client_message_id": clientID}

	status, first := e.do(http.MethodPost, "/api/public/webchat/"+key+"/messages", "", payload)
	e.mustStatus(status, http.StatusAccepted, "first webchat send", first)
	if first["deduplicated"] != false || str(first, "message_id") == "" {
		t.Fatalf("first send should be accepted as new: %v", first)
	}

	status, second := e.do(http.MethodPost, "/api/public/webchat/"+key+"/messages", "", payload)
	e.mustStatus(status, http.StatusAccepted, "replayed webchat send", second)
	if second["deduplicated"] != true {
		t.Fatalf("replayed send must be deduplicated: %v", second)
	}
	if str(second, "message_id") != str(first, "message_id") {
		t.Fatalf("replayed send created a new message: %s vs %s", str(second, "message_id"), str(first, "message_id"))
	}

	convID := str(first, "conversation_id")
	status, body := e.do(http.MethodGet, "/api/conversations/"+convID, a.token, nil)
	e.mustStatus(status, http.StatusOK, "conversation detail", body)
	msgs := list(body, "messages")
	if len(msgs) != 1 {
		t.Fatalf("conversation has %d messages after a replayed send, want 1", len(msgs))
	}
	status, body = e.do(http.MethodGet, "/api/conversations", a.token, nil)
	e.mustStatus(status, http.StatusOK, "conversation list", body)
	if got := len(list(body, "conversations")); got != 1 {
		t.Fatalf("expected 1 conversation, got %d", got)
	}
}
