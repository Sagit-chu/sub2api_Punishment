package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BaseURL         string
	AdminEmail      string
	AdminPassword   string
	PollInterval    time.Duration
	LookbackWindow  time.Duration
	RetentionWindow time.Duration
	PageSize        int
	PenaltyEnabled  bool
	PenaltyAmount   float64
	PenaltyCurrency string
	MatchCodes      []string
	SQLitePath      string
	HTTPTimeout     time.Duration
	MaxRetries      int
	RetryBackoff    time.Duration
	RetryBackoffMax time.Duration
	LogLevel        string
	DryRun          bool
}

func LoadFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		BaseURL:         strings.TrimRight(strings.TrimSpace(getenv("SUB2API_BASE_URL")), "/"),
		AdminEmail:      strings.TrimSpace(getenv("SUB2API_ADMIN_EMAIL")),
		AdminPassword:   strings.TrimSpace(getenv("SUB2API_ADMIN_PASSWORD")),
		PollInterval:    durationEnv(getenv, "POLL_INTERVAL", 5*time.Second),
		LookbackWindow:  durationEnv(getenv, "LOOKBACK_WINDOW", 2*time.Minute),
		RetentionWindow: durationEnv(getenv, "RETENTION_WINDOW", 7*24*time.Hour),
		PageSize:        intEnv(getenv, "PAGE_SIZE", 100),
		PenaltyEnabled:  boolEnv(getenv, "PENALTY_ENABLED", true),
		PenaltyAmount:   floatEnv(getenv, "PENALTY_AMOUNT", 1.0),
		PenaltyCurrency: stringEnv(getenv, "PENALTY_CURRENCY", "USD"),
		MatchCodes:      splitCSV(stringEnv(getenv, "MATCH_CODES", "content_policy_violation,auto_suspected_policy_violation")),
		SQLitePath:      stringEnv(getenv, "SQLITE_PATH", "./data/punishment.db"),
		HTTPTimeout:     durationEnv(getenv, "HTTP_TIMEOUT", 10*time.Second),
		MaxRetries:      intEnv(getenv, "MAX_RETRIES", 5),
		RetryBackoff:    durationEnv(getenv, "RETRY_BACKOFF", 2*time.Second),
		RetryBackoffMax: durationEnv(getenv, "RETRY_BACKOFF_MAX", 60*time.Second),
		LogLevel:        stringEnv(getenv, "LOG_LEVEL", "info"),
		DryRun:          boolEnv(getenv, "DRY_RUN", false),
	}

	switch {
	case cfg.BaseURL == "":
		return Config{}, errors.New("SUB2API_BASE_URL is required")
	case cfg.AdminEmail == "":
		return Config{}, errors.New("SUB2API_ADMIN_EMAIL is required")
	case cfg.AdminPassword == "":
		return Config{}, errors.New("SUB2API_ADMIN_PASSWORD is required")
	case cfg.PenaltyAmount <= 0:
		return Config{}, errors.New("PENALTY_AMOUNT must be greater than zero")
	case len(cfg.MatchCodes) == 0:
		return Config{}, errors.New("MATCH_CODES must not be empty")
	}

	return cfg, nil
}

func stringEnv(getenv func(string) string, key, fallback string) string {
	if value := strings.TrimSpace(getenv(key)); value != "" {
		return value
	}
	return fallback
}

func boolEnv(getenv func(string) string, key string, fallback bool) bool {
	value := strings.TrimSpace(getenv(key))
	if value == "" {
		return fallback
	}
	switch strings.ToLower(value) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func intEnv(getenv func(string) string, key string, fallback int) int {
	value := strings.TrimSpace(getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func floatEnv(getenv func(string) string, key string, fallback float64) float64 {
	value := strings.TrimSpace(getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func durationEnv(getenv func(string) string, key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (c Config) Usage() string {
	return fmt.Sprintf("base=%s page_size=%d dry_run=%t", c.BaseURL, c.PageSize, c.DryRun)
}
