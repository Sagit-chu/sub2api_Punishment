package config

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BaseURL              string
	AdminEmail           string
	AdminPassword        string
	PollInterval         time.Duration
	LookbackWindow       time.Duration
	RetentionWindow      time.Duration
	PageSize             int
	PenaltyEnabled       bool
	PenaltyAmount        float64
	PenaltyCurrency      string
	MatchCodes           []string
	SQLitePath           string
	HTTPTimeout          time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
	RetryBackoffMax      time.Duration
	LogLevel             string
	DryRun               bool
	SMTPEnabled          bool
	SMTPHost             string
	SMTPPort             int
	SMTPUsername         string
	SMTPPassword         string
	SMTPFromEmail        string
	SMTPFromName         string
	SMTPUseTLS           bool
	AlertThresholdLevels []int
	AlertEmailSubject    string
	AlertEmailTemplate   string
}

func LoadFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		BaseURL:            strings.TrimRight(strings.TrimSpace(getenv("SUB2API_BASE_URL")), "/"),
		AdminEmail:         strings.TrimSpace(getenv("SUB2API_ADMIN_EMAIL")),
		AdminPassword:      strings.TrimSpace(getenv("SUB2API_ADMIN_PASSWORD")),
		PollInterval:       durationEnv(getenv, "POLL_INTERVAL", 5*time.Second),
		LookbackWindow:     durationEnv(getenv, "LOOKBACK_WINDOW", 2*time.Minute),
		RetentionWindow:    durationEnv(getenv, "RETENTION_WINDOW", 7*24*time.Hour),
		PageSize:           intEnv(getenv, "PAGE_SIZE", 100),
		PenaltyEnabled:     boolEnv(getenv, "PENALTY_ENABLED", true),
		PenaltyAmount:      floatEnv(getenv, "PENALTY_AMOUNT", 1.0),
		PenaltyCurrency:    stringEnv(getenv, "PENALTY_CURRENCY", "USD"),
		MatchCodes:         splitCSV(stringEnv(getenv, "MATCH_CODES", "content_policy_violation,auto_suspected_policy_violation")),
		SQLitePath:         stringEnv(getenv, "SQLITE_PATH", "./data/punishment.db"),
		HTTPTimeout:        durationEnv(getenv, "HTTP_TIMEOUT", 10*time.Second),
		MaxRetries:         intEnv(getenv, "MAX_RETRIES", 5),
		RetryBackoff:       durationEnv(getenv, "RETRY_BACKOFF", 2*time.Second),
		RetryBackoffMax:    durationEnv(getenv, "RETRY_BACKOFF_MAX", 60*time.Second),
		LogLevel:           stringEnv(getenv, "LOG_LEVEL", "info"),
		DryRun:             boolEnv(getenv, "DRY_RUN", false),
		SMTPEnabled:        boolEnv(getenv, "SMTP_ENABLED", false),
		SMTPHost:           strings.TrimSpace(getenv("SMTP_HOST")),
		SMTPUsername:       strings.TrimSpace(getenv("SMTP_USERNAME")),
		SMTPPassword:       strings.TrimSpace(getenv("SMTP_PASSWORD")),
		SMTPFromEmail:      strings.TrimSpace(getenv("SMTP_FROM_EMAIL")),
		SMTPFromName:       stringEnv(getenv, "SMTP_FROM_NAME", "Sub2API Punishment"),
		SMTPUseTLS:         boolEnv(getenv, "SMTP_USE_TLS", true),
		AlertEmailSubject:  stringEnv(getenv, "ALERT_EMAIL_SUBJECT", "[Sub2API] Account policy warning"),
		AlertEmailTemplate: strings.TrimSpace(getenv("ALERT_EMAIL_TEMPLATE")),
	}

	smtpPort, err := smtpPortEnv(getenv, cfg.SMTPEnabled)
	if err != nil {
		return Config{}, err
	}
	cfg.SMTPPort = smtpPort

	thresholds, err := intCSVEnv(getenv("ALERT_THRESHOLD_LEVELS"))
	if err != nil {
		return Config{}, err
	}
	cfg.AlertThresholdLevels = thresholds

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
	case cfg.SMTPEnabled && cfg.SMTPHost == "":
		return Config{}, errors.New("SMTP_HOST is required when SMTP_ENABLED=true")
	case cfg.SMTPEnabled && cfg.SMTPPort <= 0:
		return Config{}, errors.New("SMTP_PORT must be greater than zero when SMTP_ENABLED=true")
	case cfg.SMTPEnabled && cfg.SMTPFromEmail == "":
		return Config{}, errors.New("SMTP_FROM_EMAIL is required when SMTP_ENABLED=true")
	case cfg.SMTPEnabled && len(cfg.AlertThresholdLevels) == 0:
		return Config{}, errors.New("ALERT_THRESHOLD_LEVELS must not be empty when SMTP_ENABLED=true")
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

func smtpPortEnv(getenv func(string) string, enabled bool) (int, error) {
	value := strings.TrimSpace(getenv("SMTP_PORT"))
	if value == "" {
		return 587, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		if enabled {
			return 0, fmt.Errorf("SMTP_PORT must be a positive integer when SMTP_ENABLED=true")
		}
		return 587, nil
	}
	return parsed, nil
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

func intCSVEnv(raw string) ([]int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) == 1 && strings.TrimSpace(parts[0]) == "" {
		return nil, nil
	}

	seen := make(map[int]struct{}, len(parts))
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		value, err := strconv.Atoi(trimmed)
		if err != nil || value <= 0 {
			return nil, fmt.Errorf("ALERT_THRESHOLD_LEVELS contains invalid positive integer %q", trimmed)
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}

	sort.Ints(out)
	return out, nil
}

func (c Config) Usage() string {
	return fmt.Sprintf("base=%s page_size=%d dry_run=%t", c.BaseURL, c.PageSize, c.DryRun)
}
