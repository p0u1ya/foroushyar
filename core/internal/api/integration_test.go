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
	"net/url"
	"os"
	"strings"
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
	srv  *api.Server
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
		PaymentTTL:            10 * time.Second, // expiry is driven by sweeping with a future clock
		OrderSweepInterval:    time.Hour,
		PaymentReconcileAfter: time.Hour,
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := api.New(cfg, pool, rdb, log)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &testEnv{t: t, base: ts.URL, cfg: cfg, pool: pool, srv: srv}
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

// --- orders, money and stock -------------------------------------------------

// toolCall invokes a tool endpoint with a fresh agent run for the conversation,
// so idempotency caching never hides a changed state between calls.
func (e *testEnv) toolCall(b business, convID, path string, body map[string]any) map[string]any {
	e.t.Helper()
	tok := e.toolToken(b, convID, e.newRun(b, convID))
	status, env := e.do(http.MethodPost, "/internal/tools"+path, tok, body)
	if status != http.StatusOK {
		e.t.Fatalf("tool %s: status %d body %v", path, status, env)
	}
	if env["ok"] != true {
		e.t.Fatalf("tool %s returned an error envelope: %v", path, env)
	}
	return obj(env, "data")
}

func (e *testEnv) stockOf(itemID string) int {
	e.t.Helper()
	var stock int
	if err := e.pool.QueryRow(context.Background(), `SELECT stock FROM catalog_items WHERE id=$1`, itemID).Scan(&stock); err != nil {
		e.t.Fatalf("read stock: %v", err)
	}
	return stock
}

func (e *testEnv) orderRow(orderID string) (status string, flagged bool, cancelledAt, paidAt *time.Time) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(),
		`SELECT status, flagged_for_review, cancelled_at, paid_at FROM orders WHERE id=$1`, orderID).
		Scan(&status, &flagged, &cancelledAt, &paidAt); err != nil {
		e.t.Fatalf("read order %s: %v", orderID, err)
	}
	return
}

func (e *testEnv) paymentStatus(paymentID string) string {
	e.t.Helper()
	var status string
	if err := e.pool.QueryRow(context.Background(), `SELECT status FROM payments WHERE id=$1`, paymentID).Scan(&status); err != nil {
		e.t.Fatalf("read payment %s: %v", paymentID, err)
	}
	return status
}

func (e *testEnv) conversationHasMessage(b business, convID, needle string) bool {
	e.t.Helper()
	status, body := e.do(http.MethodGet, "/api/conversations/"+convID, b.token, nil)
	e.mustStatus(status, http.StatusOK, "conversation detail", body)
	for _, raw := range list(body, "messages") {
		if strings.Contains(str(raw.(map[string]any), "content"), needle) {
			return true
		}
	}
	return false
}

// TestIntegrationOrderLifecycle drives orders through the real tool API and
// the expiry sweeper: delivery details are required for physical goods, an
// unpaid order expires and returns its stock, a late payment re-takes the
// stock (or flags the order when it cannot), and the owner can cancel unpaid
// orders and fulfil paid ones.
func TestIntegrationOrderLifecycle(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	a := e.signup("کلینیک آرام")
	b := e.signup("فروشگاه دوم")
	e.openAllWeek(a)
	productID := e.createCatalogItem(a, map[string]any{
		"kind": "product", "name": "کرم آبرسان صورت", "description": "آبرسان", "price_toman": 285000, "stock": 5, "active": true,
	})
	_, key := e.createWebChannel(a)
	convID := e.webchatVisitor(key)

	addToCart := func(qty int) {
		t.Helper()
		data := e.toolCall(a, convID, "/cart/add", map[string]any{"item_id": productID, "quantity": qty})
		if data["added"] != true {
			t.Fatalf("add_to_cart failed: %v", data)
		}
	}
	placeOrder := func() map[string]any {
		t.Helper()
		return e.toolCall(a, convID, "/orders", map[string]any{})
	}
	placeAndExpect := func(wantStock int) (orderID string) {
		t.Helper()
		data := placeOrder()
		if data["placed"] != true {
			t.Fatalf("place_order did not place: %v", data)
		}
		order := obj(data, "order")
		if got := e.stockOf(productID); got != wantStock {
			t.Fatalf("stock after placing order = %d, want %d", got, wantStock)
		}
		return str(order, "order_id")
	}
	createLink := func(orderID string) (paymentID, token, paymentURL string) {
		t.Helper()
		data := e.toolCall(a, convID, "/payments/link", map[string]any{"order_id": orderID})
		if data["created"] != true {
			t.Fatalf("create_payment_link did not create: %v", data)
		}
		paymentURL = str(data, "payment_url")
		u, err := url.Parse(paymentURL)
		if err != nil {
			t.Fatalf("payment_url is not a URL: %q", paymentURL)
		}
		return str(data, "payment_id"), u.Query().Get("token"), paymentURL
	}
	completePayment := func(paymentID, token string) map[string]any {
		t.Helper()
		status, body := e.do(http.MethodPost, "/api/public/payments/"+paymentID+"/complete", "", map[string]any{"token": token})
		e.mustStatus(status, http.StatusOK, "complete test payment", body)
		if body["paid"] != true {
			t.Fatalf("payment completion did not report paid: %v", body)
		}
		return body
	}

	// 1) A product order without delivery details is refused; stock is untouched.
	addToCart(2)
	data := placeOrder()
	if data["placed"] != false || str(data, "reason") != "missing_delivery_info" {
		t.Fatalf("expected missing_delivery_info, got %v", data)
	}
	missing := list(data, "missing")
	if len(missing) != 3 {
		t.Fatalf("expected 3 missing delivery fields, got %v", missing)
	}
	if got := e.stockOf(productID); got != 5 {
		t.Fatalf("stock changed on a refused order: %d", got)
	}

	// 2) Invalid phone is reported as saved=false so the agent can ask again.
	data = e.toolCall(a, convID, "/delivery-info", map[string]any{
		"recipient_name": "سارا محمدی", "phone": "12345", "city": "تهران", "address": "خیابان ولیعصر، پلاک ۱۰",
	})
	if data["saved"] != false || str(data, "reason") != "invalid_phone" {
		t.Fatalf("expected invalid_phone, got %v", data)
	}

	// 3) Persian digits and a +98 prefix are normalised to 09xxxxxxxxx.
	data = e.toolCall(a, convID, "/delivery-info", map[string]any{
		"recipient_name": "سارا محمدی", "phone": "۰۹۱۲۳۴۵۶۷۸۹", "city": "تهران", "address": "خیابان ولیعصر، پلاک ۱۰",
	})
	if data["saved"] != true || str(obj(data, "delivery"), "phone") != "09123456789" {
		t.Fatalf("delivery info was not saved/normalised: %v", data)
	}
	data = e.toolCall(a, convID, "/delivery-info", map[string]any{
		"recipient_name": "سارا محمدی", "phone": "+98 912 345 6789", "city": "تهران", "address": "خیابان ولیعصر، پلاک ۱۰",
	})
	if data["saved"] != true || str(obj(data, "delivery"), "phone") != "09123456789" {
		t.Fatalf("+98 phone was not normalised: %v", data)
	}

	// 4) With delivery details the order is placed: stock reserved, snapshot stored.
	order1 := placeAndExpect(3)
	ordStatus, flagged, cancelledAt, paidAt := e.orderRow(order1)
	if ordStatus != "pending_payment" || flagged || cancelledAt != nil || paidAt != nil {
		t.Fatalf("new order state: status=%s flagged=%v cancelled=%v paid=%v", ordStatus, flagged, cancelledAt, paidAt)
	}
	status, orderBody := e.do(http.MethodGet, "/api/orders?status=pending_payment", a.token, nil)
	e.mustStatus(status, http.StatusOK, "list pending orders", orderBody)
	var listed map[string]any
	for _, raw := range list(orderBody, "orders") {
		if o := raw.(map[string]any); str(o, "id") == order1 {
			listed = o
		}
	}
	if listed == nil {
		t.Fatalf("placed order %s is missing from /api/orders", order1)
	}
	if str(listed, "recipient_name") != "سارا محمدی" || str(listed, "recipient_phone") != "09123456789" ||
		str(listed, "shipping_address") != "خیابان ولیعصر، پلاک ۱۰" || str(listed, "shipping_city") != "تهران" {
		t.Fatalf("order did not snapshot delivery details: %v", listed)
	}
	if len(list(listed, "items")) != 1 || str(listed, "total_label") == "" {
		t.Fatalf("order listing is missing items or total: %v", listed)
	}

	// 5) Payment link + expiry sweep: order cancelled, stock returned, customer told.
	pay1, token1, _ := createLink(order1)
	expired, err := e.srv.ExpireUnpaidOrders(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("ExpireUnpaidOrders: %v", err)
	}
	if expired < 1 {
		t.Fatalf("expected at least one expired order, got %d", expired)
	}
	ordStatus, _, cancelledAt, _ = e.orderRow(order1)
	if ordStatus != "cancelled" || cancelledAt == nil {
		t.Fatalf("expired order state: status=%s cancelledAt=%v", ordStatus, cancelledAt)
	}
	if got := e.stockOf(productID); got != 5 {
		t.Fatalf("stock after expiry = %d, want 5", got)
	}
	if got := e.paymentStatus(pay1); got != "cancelled" {
		t.Fatalf("payment status after expiry = %s, want cancelled", got)
	}
	if !e.conversationHasMessage(a, convID, "مهلت پرداخت") {
		t.Fatalf("customer was not told about the expiry")
	}
	data = e.toolCall(a, convID, "/payments/link", map[string]any{"order_id": order1})
	if data["created"] != false || str(data, "reason") != "order_cancelled" {
		t.Fatalf("expired order should not get a new payment link: %v", data)
	}

	// 6) A late payment re-takes the stock and reopens the order.
	body := completePayment(pay1, token1)
	if body["needs_review"] != false {
		t.Fatalf("late payment with stock available should not need review: %v", body)
	}
	ordStatus, flagged, cancelledAt, paidAt = e.orderRow(order1)
	if ordStatus != "paid" || flagged || cancelledAt != nil || paidAt == nil {
		t.Fatalf("late-paid order state: status=%s flagged=%v cancelled=%v paid=%v", ordStatus, flagged, cancelledAt, paidAt)
	}
	if got := e.stockOf(productID); got != 3 {
		t.Fatalf("stock after late payment = %d, want 3", got)
	}
	if got := e.paymentStatus(pay1); got != "paid" {
		t.Fatalf("payment status after late payment = %s, want paid", got)
	}
	if !e.conversationHasMessage(a, convID, "پرداخت شما با موفقیت تأیید شد") {
		t.Fatalf("customer was not told about the late payment confirmation")
	}

	// 7) Fulfil the paid order; a fulfilled order cannot be cancelled.
	status, body = e.do(http.MethodPost, "/api/orders/"+order1+"/fulfill", a.token, nil)
	e.mustStatus(status, http.StatusOK, "fulfil paid order", body)
	if str(obj(body, "order"), "status") != "fulfilled" {
		t.Fatalf("fulfil did not move the order to fulfilled: %v", body)
	}
	status, body = e.do(http.MethodPost, "/api/orders/"+order1+"/cancel", a.token, nil)
	e.mustStatus(status, http.StatusConflict, "cancel fulfilled order", body)

	// 8) Cancelling an unpaid order returns the stock; a second cancel is a conflict.
	addToCart(1)
	order2 := placeAndExpect(2)
	status, body = e.do(http.MethodPost, "/api/orders/"+order2+"/cancel", a.token, nil)
	e.mustStatus(status, http.StatusOK, "cancel unpaid order", body)
	if str(obj(body, "order"), "status") != "cancelled" {
		t.Fatalf("cancel did not move the order to cancelled: %v", body)
	}
	if got := e.stockOf(productID); got != 3 {
		t.Fatalf("stock after owner cancel = %d, want 3", got)
	}
	if !e.conversationHasMessage(a, convID, "توسط فروشگاه لغو شد") {
		t.Fatalf("customer was not told about the cancellation")
	}
	status, body = e.do(http.MethodPost, "/api/orders/"+order2+"/cancel", a.token, nil)
	e.mustStatus(status, http.StatusConflict, "cancel cancelled order again", body)

	// 9) A paid order cannot be cancelled; only paid orders can be fulfilled.
	addToCart(1)
	order3 := placeAndExpect(2)
	pay3, token3, _ := createLink(order3)
	body = completePayment(pay3, token3)
	if body["needs_review"] != false {
		t.Fatalf("normal payment should not need review: %v", body)
	}
	status, body = e.do(http.MethodPost, "/api/orders/"+order3+"/cancel", a.token, nil)
	e.mustStatus(status, http.StatusConflict, "cancel paid order", body)
	if errCode := str(obj(body, "error"), "code"); errCode != "paid_order_cannot_be_cancelled" {
		t.Fatalf("unexpected cancel error code: %q (%v)", errCode, body)
	}
	status, body = e.do(http.MethodPost, "/api/orders/"+order3+"/fulfill", a.token, nil)
	e.mustStatus(status, http.StatusOK, "fulfil paid order 3", body)
	status, body = e.do(http.MethodPost, "/api/orders/"+order3+"/fulfill", a.token, nil)
	e.mustStatus(status, http.StatusConflict, "fulfil already fulfilled order", body)

	// 10) Money arriving after expiry when the stock is gone: order stays
	// cancelled, payment is recorded, the order is flagged for the owner.
	addToCart(2)
	order4 := placeAndExpect(0)
	pay4, token4, _ := createLink(order4)
	if _, err := e.srv.ExpireUnpaidOrders(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("ExpireUnpaidOrders (second): %v", err)
	}
	if got := e.stockOf(productID); got != 2 {
		t.Fatalf("stock after second expiry = %d, want 2", got)
	}
	// Someone else buys almost everything before the late payment arrives.
	if _, err := e.pool.Exec(ctx, `UPDATE catalog_items SET stock=1 WHERE id=$1`, productID); err != nil {
		t.Fatalf("adjust stock: %v", err)
	}
	body = completePayment(pay4, token4)
	if body["needs_review"] != true {
		t.Fatalf("late payment without stock must need review: %v", body)
	}
	ordStatus, flagged, cancelledAt, _ = e.orderRow(order4)
	if ordStatus != "cancelled" || !flagged || cancelledAt == nil {
		t.Fatalf("flagged order state: status=%s flagged=%v cancelledAt=%v", ordStatus, flagged, cancelledAt)
	}
	if got := e.stockOf(productID); got != 1 {
		t.Fatalf("stock after flagged late payment = %d, want 1 (never negative)", got)
	}
	if got := e.paymentStatus(pay4); got != "paid" {
		t.Fatalf("payment status after flagged late payment = %s, want paid (money was received)", got)
	}
	if !e.conversationHasMessage(a, convID, "موجودی یکی از اقلام") {
		t.Fatalf("customer was not told honestly about the stock problem")
	}
	status, body = e.do(http.MethodGet, "/api/orders?flagged=true", a.token, nil)
	e.mustStatus(status, http.StatusOK, "flagged orders", body)
	foundFlagged := false
	for _, raw := range list(body, "orders") {
		if o := raw.(map[string]any); str(o, "id") == order4 {
			foundFlagged = true
			if str(o, "review_reason") != "paid_after_expiry_out_of_stock" {
				t.Fatalf("unexpected review_reason: %v", o["review_reason"])
			}
		}
	}
	if !foundFlagged {
		t.Fatalf("flagged order %s is missing from /api/orders?flagged=true", order4)
	}

	// 11) The conversation detail lists the conversation's orders.
	status, body = e.do(http.MethodGet, "/api/conversations/"+convID, a.token, nil)
	e.mustStatus(status, http.StatusOK, "conversation detail with orders", body)
	if got := len(list(body, "orders")); got != 4 {
		t.Fatalf("conversation detail lists %d orders, want 4", got)
	}

	// 12) Cross-tenant: B sees no orders and cannot cancel A's order.
	status, body = e.do(http.MethodGet, "/api/orders", b.token, nil)
	e.mustStatus(status, http.StatusOK, "B list orders", body)
	if got := len(list(body, "orders")); got != 0 {
		t.Fatalf("tenant B sees %d orders, want 0", got)
	}
	status, body = e.do(http.MethodPost, "/api/orders/"+order2+"/cancel", b.token, nil)
	e.mustStatus(status, http.StatusNotFound, "B cancel A's order", body)
}
