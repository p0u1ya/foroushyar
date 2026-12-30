package config

import (
	"strings"
	"testing"
	"time"
)

// setBaseEnv sets a complete, valid development configuration.
func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APP_ENV", "development")
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db?sslmode=disable")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("JWT_SECRET", "dev-only-jwt-secret-change-me-before-production")
	t.Setenv("TOOL_TOKEN_SECRET", "dev-only-tool-token-secret-change-me-before-prod")
	t.Setenv("CREDENTIALS_KEY", "dev-only-credentials-key-change-me-before-prod")
	t.Setenv("INTERNAL_API_TOKEN", "dev-only-internal-token-change-me-before-prod")
	t.Setenv("SEED_DEMO", "false")
	t.Setenv("DEMO_OWNER_PASSWORD", "")
	t.Setenv("PAYMENT_PROVIDER", "test")
	t.Setenv("AGENT_TIMEOUT", "")
	t.Setenv("JOB_MAX_ATTEMPTS", "")
	t.Setenv("JOB_RETRY_BACKOFF", "")
}

func TestDefaultsFavourSlowLLMProviders(t *testing.T) {
	setBaseEnv(t)
	c, err := Load()
	if err != nil {
		t.Fatalf("development config rejected: %v", err)
	}
	if c.AgentTimeout != 10*time.Minute {
		t.Errorf("AgentTimeout default = %v, want 10m", c.AgentTimeout)
	}
	if c.JobMaxAttempts != 2 {
		t.Errorf("JobMaxAttempts default = %d, want 2", c.JobMaxAttempts)
	}
	if c.JobRetryBackoff != 30*time.Second {
		t.Errorf("JobRetryBackoff default = %v, want 30s", c.JobRetryBackoff)
	}
}

func TestDemoSeedRequiresOwnerSetPassword(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("SEED_DEMO", "true")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DEMO_OWNER_PASSWORD") {
		t.Fatalf("SEED_DEMO without DEMO_OWNER_PASSWORD must fail, got %v", err)
	}
	t.Setenv("DEMO_OWNER_PASSWORD", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DEMO_OWNER_PASSWORD") {
		t.Fatalf("too short DEMO_OWNER_PASSWORD must fail, got %v", err)
	}
	t.Setenv("DEMO_OWNER_PASSWORD", "a-strong-owner-password")
	if _, err := Load(); err != nil {
		t.Fatalf("valid demo configuration rejected: %v", err)
	}
}

func TestPublicModeRejectsPlaceholderSecrets(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("PAYMENT_PROVIDER", "zarinpal")
	t.Setenv("ZARINPAL_MERCHANT_ID", "merchant-id")
	// The sample secrets from .env.example are fine in development only.
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("production with sample secrets must fail, got %v", err)
	}

	// Strong, non-placeholder secrets pass.
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("TOOL_TOKEN_SECRET", "abcdef0123456789abcdef0123456789")
	t.Setenv("CREDENTIALS_KEY", "fedcba9876543210fedcba9876543210")
	t.Setenv("INTERNAL_API_TOKEN", "0123456789abcdef01234567")
	if _, err := Load(); err != nil {
		t.Fatalf("production with strong secrets rejected: %v", err)
	}

	// Short secrets are rejected outside development.
	t.Setenv("JWT_SECRET", "short-but-not-a-placeholder")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "at least 32") {
		t.Fatalf("short JWT_SECRET in production must fail, got %v", err)
	}
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("INTERNAL_API_TOKEN", "too-short-token")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "at least 24") {
		t.Fatalf("short INTERNAL_API_TOKEN in production must fail, got %v", err)
	}
}

func TestProductionStillRefusesDemoSeedAndTestPayments(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("TOOL_TOKEN_SECRET", "abcdef0123456789abcdef0123456789")
	t.Setenv("CREDENTIALS_KEY", "fedcba9876543210fedcba9876543210")
	t.Setenv("INTERNAL_API_TOKEN", "0123456789abcdef01234567")

	// PAYMENT_PROVIDER=test is refused.
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "PAYMENT_PROVIDER=test") {
		t.Fatalf("production with test payments must fail, got %v", err)
	}
	t.Setenv("PAYMENT_PROVIDER", "zarinpal")
	t.Setenv("ZARINPAL_MERCHANT_ID", "merchant-id")
	t.Setenv("SEED_DEMO", "true")
	t.Setenv("DEMO_OWNER_PASSWORD", "a-strong-owner-password")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SEED_DEMO") {
		t.Fatalf("production with SEED_DEMO must fail, got %v", err)
	}
}
