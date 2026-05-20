package config

import (
	"testing"
	"time"
)

func TestLoadFromEnvRequiresBaseURLAdminEmailAndPassword(t *testing.T) {
	_, err := LoadFromEnv(func(string) string { return "" })
	if err == nil {
		t.Fatal("expected missing required env error")
	}
}

func TestLoadFromEnvAppliesDefaults(t *testing.T) {
	cfg, err := LoadFromEnv(func(key string) string {
		switch key {
		case "SUB2API_BASE_URL":
			return "https://relay.example.com"
		case "SUB2API_ADMIN_EMAIL":
			return "admin@example.com"
		case "SUB2API_ADMIN_PASSWORD":
			return "secret"
		default:
			return ""
		}
	})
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
