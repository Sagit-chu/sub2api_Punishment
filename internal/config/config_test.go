package config

import (
	"reflect"
	"testing"
	"time"
)

func testEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestLoadFromEnvRequiresBaseURLAdminEmailAndPassword(t *testing.T) {
	_, err := LoadFromEnv(func(string) string { return "" })
	if err == nil {
		t.Fatal("expected missing required env error")
	}
}

func TestLoadFromEnvAlertConfigDefaultsDisabled(t *testing.T) {
	cfg, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
	}))
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	if cfg.SMTPEnabled {
		t.Fatal("SMTPEnabled should default to false")
	}
	if cfg.SMTPPort != 587 {
		t.Fatalf("SMTPPort = %d, want 587", cfg.SMTPPort)
	}
	if cfg.SMTPFromName != "Sub2API Punishment" {
		t.Fatalf("SMTPFromName = %q, want Sub2API Punishment", cfg.SMTPFromName)
	}
	if !cfg.SMTPUseTLS {
		t.Fatal("SMTPUseTLS should default to true")
	}
	if cfg.AlertEmailSubject != "[Sub2API] Account policy warning" {
		t.Fatalf("AlertEmailSubject = %q, want default subject", cfg.AlertEmailSubject)
	}
	if len(cfg.AlertThresholdLevels) != 0 {
		t.Fatalf("AlertThresholdLevels = %#v, want empty when SMTP is disabled", cfg.AlertThresholdLevels)
	}
}

func TestLoadFromEnvParsesSortedUniqueThresholds(t *testing.T) {
	cfg, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
		"SMTP_ENABLED":           "true",
		"SMTP_HOST":              "smtp.example.com",
		"SMTP_FROM_EMAIL":        "mailer@example.com",
		"ALERT_THRESHOLD_LEVELS": "10,3,5,3,10,7",
	}))
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	want := []int{3, 5, 7, 10}
	if !reflect.DeepEqual(cfg.AlertThresholdLevels, want) {
		t.Fatalf("AlertThresholdLevels = %#v, want %#v", cfg.AlertThresholdLevels, want)
	}
}

func TestLoadFromEnvRejectsInvalidThresholdValue(t *testing.T) {
	_, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
		"SMTP_ENABLED":           "true",
		"SMTP_HOST":              "smtp.example.com",
		"SMTP_FROM_EMAIL":        "mailer@example.com",
		"ALERT_THRESHOLD_LEVELS": "3,0,5",
	}))
	if err == nil {
		t.Fatal("expected invalid threshold error")
	}
}

func TestLoadFromEnvRejectsInvalidSMTPPort(t *testing.T) {
	_, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
		"SMTP_ENABLED":           "true",
		"SMTP_HOST":              "smtp.example.com",
		"SMTP_PORT":              "abc",
		"SMTP_FROM_EMAIL":        "mailer@example.com",
		"ALERT_THRESHOLD_LEVELS": "3,5",
	}))
	if err == nil {
		t.Fatal("expected invalid SMTP port error")
	}
}

func TestLoadFromEnvIgnoresInvalidSMTPPortWhenDisabled(t *testing.T) {
	cfg, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
		"SMTP_PORT":              "abc",
	}))
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	if cfg.SMTPPort != 587 {
		t.Fatalf("SMTPPort = %d, want default 587 when SMTP is disabled", cfg.SMTPPort)
	}
}

func TestLoadFromEnvRejectsEnabledSMTPWithoutThresholds(t *testing.T) {
	_, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
		"SMTP_ENABLED":           "true",
		"SMTP_HOST":              "smtp.example.com",
		"SMTP_FROM_EMAIL":        "mailer@example.com",
	}))
	if err == nil {
		t.Fatal("expected missing thresholds error")
	}
}

func TestLoadFromEnvLeavesExistingRuntimeDefaultsUntouched(t *testing.T) {
	cfg, err := LoadFromEnv(testEnv(map[string]string{
		"SUB2API_BASE_URL":       "https://relay.example.com",
		"SUB2API_ADMIN_EMAIL":    "admin@example.com",
		"SUB2API_ADMIN_PASSWORD": "secret",
	}))
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	if cfg.PollInterval != 5*time.Second {
		t.Fatalf("PollInterval = %v, want 5s", cfg.PollInterval)
	}
	if cfg.LookbackWindow != 2*time.Minute {
		t.Fatalf("LookbackWindow = %v, want 2m", cfg.LookbackWindow)
	}
	if !cfg.PenaltyEnabled {
		t.Fatal("PenaltyEnabled should default to true")
	}
	if cfg.PageSize != 100 {
		t.Fatalf("PageSize = %d, want 100", cfg.PageSize)
	}
	if cfg.RetentionWindow != 7*24*time.Hour {
		t.Fatalf("RetentionWindow = %v, want 168h", cfg.RetentionWindow)
	}
	if cfg.DryRun {
		t.Fatal("DryRun should default to false and be enabled explicitly during rollout")
	}
}
