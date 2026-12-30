package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every runtime setting. Nothing secret is hard-coded: values come
// from the environment (and an optional, git-ignored .env file).
type Config struct {
	Env                   string
	Port                  string
	DatabaseURL           string
	RedisURL              string
	JWTSecret             string
	ToolTokenSecret       string
	CredentialsKey        string
	PublicBaseURL         string
	PanelBaseURL          string
	AgentServiceURL       string
	InternalAPIToken      string
	PaymentProvider       string
	ZarinpalMerchantID    string
	ZarinpalBaseURL       string
	ZarinpalStartPayURL   string
	ZarinpalCallbackURL   string
	TelegramAPIBase       string
	TelegramWebhookBase   string
	TelegramValidate      bool
	CORSOrigins           []string
	SeedDemo              bool
	DemoOwnerPassword     string
	MaxToolCallsPerRun    int
	ToolRateLimitPerMin   int
	AgentTimeout          time.Duration
	JobMaxAttempts        int
	JobRetryBackoff       time.Duration
	WorkerConcurrency     int
	FollowUpInterval      time.Duration
	MaxAgentHistory       int
	AccessTokenTTL        time.Duration
	ToolTokenTTL          time.Duration
	PublicRateLimitPerMin int
	PaymentTTL            time.Duration
	OrderSweepInterval    time.Duration
	PaymentReconcileAfter time.Duration
	OwnerNotifyPerMinute  int
}

func Load() (Config, error) {
	loadDotEnv(".env")
	loadDotEnv("../.env")

	c := Config{
		Env:                   get("APP_ENV", "development"),
		Port:                  get("PORT", "8080"),
		DatabaseURL:           get("DATABASE_URL", ""),
		RedisURL:              get("REDIS_URL", ""),
		JWTSecret:             get("JWT_SECRET", ""),
		ToolTokenSecret:       get("TOOL_TOKEN_SECRET", ""),
		CredentialsKey:        get("CREDENTIALS_KEY", ""),
		PublicBaseURL:         strings.TrimRight(get("PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		PanelBaseURL:          strings.TrimRight(get("PANEL_BASE_URL", "http://localhost:3000"), "/"),
		AgentServiceURL:       strings.TrimRight(get("AGENT_SERVICE_URL", "http://localhost:8000"), "/"),
		InternalAPIToken:      get("INTERNAL_API_TOKEN", ""),
		PaymentProvider:       strings.ToLower(get("PAYMENT_PROVIDER", "test")),
		ZarinpalMerchantID:    get("ZARINPAL_MERCHANT_ID", ""),
		ZarinpalBaseURL:       strings.TrimRight(get("ZARINPAL_BASE_URL", "https://payment.zarinpal.com"), "/"),
		ZarinpalStartPayURL:   strings.TrimRight(get("ZARINPAL_START_PAY_URL", "https://payment.zarinpal.com/pg/StartPay"), "/"),
		ZarinpalCallbackURL:   get("ZARINPAL_CALLBACK_URL", ""),
		TelegramAPIBase:       strings.TrimRight(get("TELEGRAM_API_BASE", "https://api.telegram.org"), "/"),
		TelegramWebhookBase:   strings.TrimRight(get("TELEGRAM_WEBHOOK_BASE_URL", ""), "/"),
		TelegramValidate:      getBool("TELEGRAM_VALIDATE", true),
		CORSOrigins:           splitCSV(get("CORS_ORIGINS", "http://localhost:3000,http://localhost:5173")),
		SeedDemo:              getBool("SEED_DEMO", false),
		DemoOwnerPassword:     os.Getenv("DEMO_OWNER_PASSWORD"),
		MaxToolCallsPerRun:    getInt("MAX_TOOL_CALLS_PER_RUN", 30),
		ToolRateLimitPerMin:   getInt("TOOL_RATE_LIMIT_PER_MIN", 240),
		AgentTimeout:          getDuration("AGENT_TIMEOUT", 10*time.Minute),
		JobMaxAttempts:        getInt("JOB_MAX_ATTEMPTS", 2),
		JobRetryBackoff:       getDuration("JOB_RETRY_BACKOFF", 30*time.Second),
		WorkerConcurrency:     getInt("WORKER_CONCURRENCY", 2),
		FollowUpInterval:      getDuration("FOLLOWUP_INTERVAL", 5*time.Minute),
		MaxAgentHistory:       getInt("MAX_AGENT_HISTORY", 20),
		AccessTokenTTL:        getDuration("ACCESS_TOKEN_TTL", 24*time.Hour),
		ToolTokenTTL:          getDuration("TOOL_TOKEN_TTL", 10*time.Minute),
		PublicRateLimitPerMin: getInt("PUBLIC_RATE_LIMIT_PER_MIN", 40),
		PaymentTTL:            time.Duration(getInt("PAYMENT_TTL_MINUTES", 30)) * time.Minute,
		OrderSweepInterval:    getDuration("ORDER_SWEEP_INTERVAL", time.Minute),
		PaymentReconcileAfter: getDuration("PAYMENT_RECONCILE_AFTER", 10*time.Minute),
		OwnerNotifyPerMinute:  getInt("OWNER_NOTIFY_MAX_PER_MINUTE", 20),
	}
	if c.OwnerNotifyPerMinute <= 0 {
		c.OwnerNotifyPerMinute = 20
	}
	if c.PaymentTTL <= 0 {
		c.PaymentTTL = 30 * time.Minute
	}
	if c.OrderSweepInterval <= 0 {
		c.OrderSweepInterval = time.Minute
	}
	if c.PaymentReconcileAfter <= 0 {
		c.PaymentReconcileAfter = 10 * time.Minute
	}
	if c.AgentTimeout <= 0 {
		c.AgentTimeout = 10 * time.Minute
	}
	if c.JobMaxAttempts <= 0 {
		c.JobMaxAttempts = 2
	}
	if c.JobRetryBackoff <= 0 {
		c.JobRetryBackoff = 30 * time.Second
	}

	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if c.RedisURL == "" {
		return c, errors.New("REDIS_URL is required")
	}
	if len(c.JWTSecret) < 16 {
		return c, errors.New("JWT_SECRET must be at least 16 characters")
	}
	if len(c.ToolTokenSecret) < 16 {
		return c, errors.New("TOOL_TOKEN_SECRET must be at least 16 characters")
	}
	if c.CredentialsKey == "" {
		return c, errors.New("CREDENTIALS_KEY is required")
	}
	if c.InternalAPIToken == "" {
		return c, errors.New("INTERNAL_API_TOKEN is required")
	}
	if c.PaymentProvider != "test" && c.PaymentProvider != "zarinpal" {
		return c, fmt.Errorf("unsupported PAYMENT_PROVIDER %q", c.PaymentProvider)
	}
	if c.PaymentProvider == "zarinpal" && c.ZarinpalMerchantID == "" {
		return c, errors.New("ZARINPAL_MERCHANT_ID is required when PAYMENT_PROVIDER=zarinpal")
	}
	if c.SeedDemo && len([]rune(c.DemoOwnerPassword)) < 8 {
		return c, errors.New("DEMO_OWNER_PASSWORD (at least 8 characters) is required when SEED_DEMO=true")
	}
	if c.Env != "development" {
		// Public / production mode: never run with the sample secrets that
		// ship in .env.example and docker-compose.
		secrets := map[string]string{
			"JWT_SECRET":         c.JWTSecret,
			"TOOL_TOKEN_SECRET":  c.ToolTokenSecret,
			"CREDENTIALS_KEY":    c.CredentialsKey,
			"INTERNAL_API_TOKEN": c.InternalAPIToken,
		}
		for name, value := range secrets {
			if looksLikePlaceholder(value) {
				return c, fmt.Errorf("%s still contains a sample/placeholder value; set a real secret when APP_ENV=%s", name, c.Env)
			}
			if name != "INTERNAL_API_TOKEN" && len(value) < 32 {
				return c, fmt.Errorf("%s must be at least 32 characters when APP_ENV=%s", name, c.Env)
			}
			if name == "INTERNAL_API_TOKEN" && len(value) < 24 {
				return c, fmt.Errorf("%s must be at least 24 characters when APP_ENV=%s", name, c.Env)
			}
		}
	}
	if c.Env == "production" {
		if c.SeedDemo {
			return c, errors.New("SEED_DEMO must be disabled in production")
		}
		if c.PaymentProvider == "test" {
			return c, errors.New("PAYMENT_PROVIDER=test is not allowed in production")
		}
	}
	return c, nil
}

// looksLikePlaceholder reports whether a secret still looks like one of the
// sample values shipped in .env.example / docker-compose.
func looksLikePlaceholder(v string) bool {
	l := strings.ToLower(v)
	for _, marker := range []string{"dev-only", "change-me", "changeme", "change_me", "replace-me", "replaceme", "your-secret", "example"} {
		if strings.Contains(l, marker) {
			return true
		}
	}
	return false
}

func (c Config) IsProduction() bool { return c.Env == "production" }

func (c Config) PaymentPublicBase() string {
	if c.ZarinpalCallbackURL != "" {
		return strings.TrimRight(c.ZarinpalCallbackURL, "/")
	}
	return c.PublicBaseURL
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

func get(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func getBool(k string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func getInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func getDuration(k string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

func splitCSV(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
