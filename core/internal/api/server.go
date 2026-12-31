package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/foroushyar/foroushyar/core/internal/agentclient"
	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/channel"
	"github.com/foroushyar/foroushyar/core/internal/config"
	"github.com/foroushyar/foroushyar/core/internal/payments"
	"github.com/foroushyar/foroushyar/core/internal/queue"
)

type ctxKey string

const (
	ctxIdentity  ctxKey = "identity"
	ctxToolClaim ctxKey = "tool_claims"
	ctxRequestID ctxKey = "request_id"
)

type Identity struct {
	UserID     string
	BusinessID string
	Role       string
	Email      string
}

func (id Identity) IsOwner() bool { return id.Role == "owner" }

type Server struct {
	cfg      config.Config
	pool     *pgxpool.Pool
	rdb      *redis.Client
	q        *queue.RedisQueue
	log      *slog.Logger
	metrics  *Metrics
	channels *channel.Registry
	telegram *channel.Telegram
	pay      payments.Provider
	agent    *agentclient.Client
	now      func() time.Time
}

type Metrics struct {
	registry     *prometheus.Registry
	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	toolCalls    *prometheus.CounterVec
	agentRuns    *prometheus.CounterVec
	queueJobs    *prometheus.CounterVec
	payments     *prometheus.CounterVec
}

func newMetrics() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		registry:     reg,
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fy_http_requests_total", Help: "HTTP requests by route and status."}, []string{"method", "route", "status"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "fy_http_request_duration_seconds", Help: "HTTP latency.", Buckets: prometheus.DefBuckets}, []string{"method", "route"}),
		toolCalls:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fy_agent_tool_calls_total", Help: "Agent tool calls."}, []string{"tool", "outcome"}),
		agentRuns:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fy_agent_runs_total", Help: "Agent runs."}, []string{"outcome"}),
		queueJobs:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fy_queue_jobs_total", Help: "Queue jobs processed."}, []string{"type", "outcome"}),
		payments:     prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fy_payments_total", Help: "Payments completed."}, []string{"provider", "outcome"}),
	}
	reg.MustRegister(m.httpRequests, m.httpDuration, m.toolCalls, m.agentRuns, m.queueJobs, m.payments)
	return m
}

func New(cfg config.Config, pool *pgxpool.Pool, rdb *redis.Client, log *slog.Logger) *Server {
	tg := channel.NewTelegram(cfg.TelegramAPIBase)
	var pay payments.Provider
	if cfg.PaymentProvider == "zarinpal" {
		pay = payments.NewZarinpal(cfg.ZarinpalBaseURL, cfg.ZarinpalStartPayURL, cfg.ZarinpalMerchantID)
	} else {
		pay = payments.TestProvider{}
	}
	s := &Server{
		cfg:      cfg,
		pool:     pool,
		rdb:      rdb,
		q:        queue.NewRedis(rdb, queue.Options{Logger: log, MaxAttempts: cfg.JobMaxAttempts, BaseBackoff: cfg.JobRetryBackoff}),
		log:      log,
		metrics:  newMetrics(),
		telegram: tg,
		channels: channel.NewRegistry(&channel.TelegramAdapter{Client: tg}, channel.WebAdapter{}, channel.InstagramAdapter{}),
		pay:      pay,
		agent:    agentclient.New(cfg.AgentServiceURL, cfg.InternalAPIToken, cfg.AgentTimeout),
		now:      func() time.Time { return time.Now() },
	}
	return s
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.middlewareRequestID)
	r.Use(s.middlewareRecover)
	r.Use(s.middlewareLogging)
	r.Use(s.middlewareSecurityHeaders)
	r.Use(s.middlewareCORS)

	r.Get("/healthz", s.handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	r.Handle("/metrics", promhttp.HandlerFor(s.metrics.registry, promhttp.HandlerOpts{}))
	r.Get("/widget.js", s.handleWidgetJS)
	r.Get("/pay/{paymentID}", s.handlePaymentPage)

	r.Post("/webhooks/telegram/{channelID}", s.handleTelegramWebhook)

	r.Route("/api", func(r chi.Router) {
		r.Post("/auth/signup", s.handleSignup)
		r.Post("/auth/login", s.handleLogin)

		// Public web-chat + payment endpoints (rate-limited per key/IP).
		r.Get("/public/webchat/{key}", s.handleWebChatConfig)
		r.Post("/public/webchat/{key}/messages", s.publicRateLimit(s.handleWebChatSend))
		r.Get("/public/webchat/{key}/messages", s.handleWebChatPoll)
		r.Post("/public/payments/{paymentID}/complete", s.handleTestPaymentComplete)
		r.Get("/payments/zarinpal/callback", s.handleZarinpalCallback)

		r.Group(func(r chi.Router) {
			r.Use(s.middlewareAuth)
			r.Get("/me", s.handleMe)
			r.Get("/team", s.handleListTeam)
			r.Post("/team", s.requireOwner(s.handleCreateTeamMember))

			r.Get("/catalog", s.handleListCatalog)
			r.Post("/catalog", s.handleCreateCatalogItem)
			r.Put("/catalog/{id}", s.handleUpdateCatalogItem)
			r.Delete("/catalog/{id}", s.handleDeleteCatalogItem)
			r.Post("/catalog/import", s.handleImportCatalog)

			r.Get("/settings", s.handleGetSettings)
			r.Put("/settings", s.requireOwner(s.handleUpdateSettings))
			r.Post("/channels/web", s.requireOwner(s.handleCreateWebChannel))
			r.Post("/channels/telegram", s.requireOwner(s.handleConnectTelegram))
			r.Post("/channels/telegram/{id}/webhook", s.requireOwner(s.handleRegisterTelegramWebhook))
			r.Delete("/channels/{id}", s.requireOwner(s.handleDisableChannel))

			r.Get("/conversations", s.handleListConversations)
			r.Get("/conversations/{id}", s.handleGetConversation)
			r.Post("/conversations/{id}/messages", s.handleHumanReply)
			r.Patch("/conversations/{id}", s.handleUpdateConversation)
			r.Post("/conversations/{id}/read", s.handleMarkConversationRead)

			r.Get("/discount-requests", s.handleListDiscountRequests)
			r.Post("/discount-requests/{id}/approve", s.requireOwner(s.handleApproveDiscount))
			r.Post("/discount-requests/{id}/reject", s.requireOwner(s.handleRejectDiscount))

			r.Get("/orders", s.handleListOrders)
			r.Post("/orders/{id}/cancel", s.requireOwner(s.handleCancelOrder))
			r.Post("/orders/{id}/fulfill", s.requireOwner(s.handleFulfillOrder))

			r.Get("/appointments", s.handleListAppointments)
			r.Post("/appointments/{id}/cancel", s.handleCancelAppointment)
			r.Post("/appointments/{id}/complete", s.handleCompleteAppointment)

			r.Post("/settings/telegram-link", s.requireOwner(s.handleCreateTelegramLink))
			r.Delete("/settings/telegram-link", s.requireOwner(s.handleDeleteTelegramLink))
			r.Post("/settings/notifications/test", s.requireOwner(s.handleTestNotification))

			r.Get("/agent-runs", s.handleListAgentRuns)
			r.Get("/agent-runs/{id}", s.handleGetAgentRun)
			r.Get("/agent-logs", s.handleListAgentLogs)

			r.Get("/reports/overview", s.handleReportsOverview)
		})
	})

	r.Route("/internal/tools", func(r chi.Router) {
		r.Use(s.middlewareToolAuth)
		r.Get("/business-info", s.toolBusinessInfo)
		r.Post("/catalog/search", s.toolCatalogSearch)
		r.Post("/catalog/get", s.toolCatalogGet)
		r.Get("/cart", s.toolGetCart)
		r.Post("/cart/add", s.toolCartAdd)
		r.Post("/cart/remove", s.toolCartRemove)
		r.Post("/orders", s.toolPlaceOrder)
		r.Post("/payments/link", s.toolCreatePaymentLink)
		r.Post("/availability/check", s.toolAvailabilityCheck)
		r.Post("/appointments", s.toolBookAppointment)
		r.Post("/appointments/list", s.toolListAppointments)
		r.Post("/appointments/cancel", s.toolCancelAppointment)
		r.Post("/discounts/request", s.toolRequestDiscount)
		r.Post("/delivery-info", s.toolSetDeliveryInfo)
		r.Post("/handoff", s.toolHandoff)
		r.Post("/run-events", s.toolRunEvents)
	})

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "مسیر یافت نشد")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "متد مجاز نیست")
	})
	return r
}

// --- middleware -------------------------------------------------------------

func (s *Server) middlewareRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 80 {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxRequestID, id)))
	})
}

func (s *Server) middlewareRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic recovered", "panic", fmt.Sprint(rec), "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "internal_error", "خطای داخلی سرور")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (s *Server) middlewareLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		route := r.URL.Path
		if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
			route = rc.RoutePattern()
		}
		dur := time.Since(start)
		s.metrics.httpRequests.WithLabelValues(r.Method, route, strconv.Itoa(sw.status)).Inc()
		s.metrics.httpDuration.WithLabelValues(r.Method, route).Observe(dur.Seconds())
		attrs := []any{
			"method", r.Method, "route", route, "status", sw.status, "duration_ms", dur.Milliseconds(),
			"request_id", requestID(r.Context()), "bytes", sw.bytes,
		}
		if id, ok := identityFrom(r.Context()); ok {
			attrs = append(attrs, "business_id", id.BusinessID, "user_id", id.UserID)
		}
		s.log.Info("http_request", attrs...)
	})
}

func (s *Server) middlewareSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) middlewareCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := strings.HasPrefix(r.URL.Path, "/api/public/") || r.URL.Path == "/widget.js"
			if !allowed {
				for _, o := range s.cfg.CORSOrigins {
					if o == origin {
						allowed = true
						break
					}
				}
			}
			if allowed {
				if strings.HasPrefix(r.URL.Path, "/api/public/") || r.URL.Path == "/widget.js" {
					w.Header().Set("Access-Control-Allow-Origin", "*")
				} else {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Vary", "Origin")
				}
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID, X-Chat-Session")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Max-Age", "600")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) middlewareAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "برای ادامه وارد شوید")
			return
		}
		claims, err := auth.ParseUserToken(s.cfg.JWTSecret, strings.TrimPrefix(h, "Bearer "), s.now())
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "نشست شما منقضی شده است")
			return
		}
		ctx := context.WithValue(r.Context(), ctxIdentity, Identity{UserID: claims.Sub, BusinessID: claims.Bid, Role: claims.Role, Email: claims.Email})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requireOwner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok || !id.IsOwner() {
			writeErr(w, http.StatusForbidden, "forbidden", "این عملیات فقط برای مالک کسب‌وکار مجاز است")
			return
		}
		next(w, r)
	}
}

func identityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxIdentity).(Identity)
	return id, ok
}

func requestID(ctx context.Context) string {
	v, _ := ctx.Value(ctxRequestID).(string)
	return v
}

// --- helpers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": apiError{Code: code, Message: message}})
}

func decodeJSON(r *http.Request, dst any) error {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(ct, "application/json") {
		return errors.New("content-type must be application/json")
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "SQLSTATE 23505")
}

func normalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func validEmail(e string) bool {
	if len(e) < 5 || len(e) > 254 || strings.ContainsAny(e, " \t\r\n") {
		return false
	}
	at := strings.LastIndex(e, "@")
	return at > 0 && at < len(e)-3 && strings.Contains(e[at+1:], ".")
}

func slugify(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r >= 'آ' && r <= 'ی') || r == 'پ' || r == 'چ' || r == 'ژ' || r == 'گ':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "business"
	}
	if len([]rune(out)) > 48 {
		out = string([]rune(out)[:48])
	}
	return out
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "core"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	checks := map[string]string{"database": "ok", "redis": "ok"}
	ready := true
	if err := s.pool.Ping(ctx); err != nil {
		checks["database"] = "unavailable"
		ready = false
	}
	if err := s.rdb.Ping(ctx).Err(); err != nil {
		checks["redis"] = "unavailable"
		ready = false
	}
	status := http.StatusOK
	if !ready {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{"status": map[bool]string{true: "ready", false: "not_ready"}[ready], "checks": checks})
}

var errNotFound = errors.New("not found")

func dbNotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
