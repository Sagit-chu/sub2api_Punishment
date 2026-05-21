# SMTP User Threshold Alerts Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add configurable SMTP warning emails that notify a punished user when their successful punishment count reaches configured threshold levels within the current retention window.

**Architecture:** Extend the existing sidecar in five places: config loading for SMTP and threshold env vars, the Sub2API client for admin user email lookup, the SQLite store for alert records and penalized-count queries, a focused `internal/alert` notifier for threshold selection and SMTP delivery, and runner integration that triggers alerts only after a successful `penalized` transition. The notifier records alert outcomes locally so email delivery failures never break punishment success and replay scanning does not re-send completed thresholds.

**Tech Stack:** Go 1.25, stdlib `net/http`, stdlib `net/smtp`, stdlib `testing`/`httptest`, `database/sql`, `modernc.org/sqlite`

---

## File Structure

Planned project layout for this feature:

- Modify: `internal/config/config.go`
  Responsibility: parse and validate SMTP env vars and threshold levels.
- Modify: `internal/config/config_test.go`
  Responsibility: lock alert config defaults, validation, and threshold parsing.
- Modify: `internal/sub2api/client.go`
  Responsibility: add authenticated admin user lookup for primary email.
- Modify: `internal/sub2api/client_test.go`
  Responsibility: verify `GET /api/v1/admin/users/:id` auth and email decoding.
- Modify: `internal/state/store.go`
  Responsibility: add `alert_records` schema, alert upsert/lookup, penalized-count query, and alert retention pruning.
- Modify: `internal/state/store_test.go`
  Responsibility: verify alert schema, state transitions, penalized counting, and pruning.
- Create: `internal/alert/notifier.go`
  Responsibility: pick the highest eligible threshold, fetch user email, render the unified template, classify outcomes, and persist alert state.
- Create: `internal/alert/notifier_test.go`
  Responsibility: pin threshold selection, missing-email behavior, retryable/permanent failures, and successful sends.
- Modify: `internal/app/types.go`
  Responsibility: thread alert config plus notifier/store/client interfaces into the runner.
- Modify: `internal/app/run.go`
  Responsibility: invoke notifier only after successful `MarkPenalized` and retention pruning.
- Modify: `internal/app/run_test.go`
  Responsibility: verify alert dispatch side effects do not break punishment flow and only happen after successful penalties.
- Modify: `cmd/sub2api-punishment/main.go`
  Responsibility: wire config, client, store, and notifier together.
- Modify: `README.md`
  Responsibility: document SMTP env vars, threshold behavior, and rollout steps.

## Task 1: Add SMTP And Threshold Config

**Files:**
- Modify: `internal/config/config.go`
- Modify: `internal/config/config_test.go`

- [ ] **Step 1: Write the failing config tests**

```go
package config

import (
	"reflect"
	"testing"
	"time"
)

func TestLoadFromEnvAlertConfigDefaultsDisabled(t *testing.T) {
	cfg, err := LoadFromEnv(func(key string) string {
		switch key {
		case "SUB2API_BASE_URL":
			return "https://api.example.com"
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
	if cfg.SMTPEnabled {
		t.Fatal("SMTPEnabled = true, want false")
	}
	if got := cfg.AlertThresholdLevels; len(got) != 0 {
		t.Fatalf("AlertThresholdLevels = %v, want empty", got)
	}
	if cfg.SMTPUseTLS != true {
		t.Fatal("SMTPUseTLS should default to true")
	}
}

func TestLoadFromEnvParsesSortedUniqueThresholds(t *testing.T) {
	cfg, err := LoadFromEnv(func(key string) string {
		switch key {
		case "SUB2API_BASE_URL":
			return "https://api.example.com"
		case "SUB2API_ADMIN_EMAIL":
			return "admin@example.com"
		case "SUB2API_ADMIN_PASSWORD":
			return "secret"
		case "SMTP_ENABLED":
			return "true"
		case "SMTP_HOST":
			return "smtp.example.com"
		case "SMTP_PORT":
			return "587"
		case "SMTP_FROM_EMAIL":
			return "noreply@example.com"
		case "ALERT_THRESHOLD_LEVELS":
			return "10,3,5,5"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	want := []int{3, 5, 10}
	if !reflect.DeepEqual(cfg.AlertThresholdLevels, want) {
		t.Fatalf("AlertThresholdLevels = %v, want %v", cfg.AlertThresholdLevels, want)
	}
	if cfg.SMTPPort != 587 {
		t.Fatalf("SMTPPort = %d, want 587", cfg.SMTPPort)
	}
	if cfg.AlertEmailSubject == "" {
		t.Fatal("AlertEmailSubject should default to a non-empty value")
	}
}

func TestLoadFromEnvRejectsEnabledSMTPWithoutThresholds(t *testing.T) {
	_, err := LoadFromEnv(func(key string) string {
		switch key {
		case "SUB2API_BASE_URL":
			return "https://api.example.com"
		case "SUB2API_ADMIN_EMAIL":
			return "admin@example.com"
		case "SUB2API_ADMIN_PASSWORD":
			return "secret"
		case "SMTP_ENABLED":
			return "true"
		case "SMTP_HOST":
			return "smtp.example.com"
		case "SMTP_FROM_EMAIL":
			return "noreply@example.com"
		default:
			return ""
		}
	})
	if err == nil {
		t.Fatal("expected threshold validation error")
	}
}

func TestLoadFromEnvRejectsInvalidThresholdValue(t *testing.T) {
	_, err := LoadFromEnv(func(key string) string {
		switch key {
		case "SUB2API_BASE_URL":
			return "https://api.example.com"
		case "SUB2API_ADMIN_EMAIL":
			return "admin@example.com"
		case "SUB2API_ADMIN_PASSWORD":
			return "secret"
		case "SMTP_ENABLED":
			return "true"
		case "SMTP_HOST":
			return "smtp.example.com"
		case "SMTP_FROM_EMAIL":
			return "noreply@example.com"
		case "ALERT_THRESHOLD_LEVELS":
			return "3,nope,10"
		default:
			return ""
		}
	})
	if err == nil {
		t.Fatal("expected invalid threshold error")
	}
}

func TestLoadFromEnvLeavesExistingRuntimeDefaultsUntouched(t *testing.T) {
	cfg, err := LoadFromEnv(func(key string) string {
		switch key {
		case "SUB2API_BASE_URL":
			return "https://api.example.com"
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
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/config -run 'TestLoadFromEnv(AlertConfigDefaultsDisabled|ParsesSortedUniqueThresholds|RejectsEnabledSMTPWithoutThresholds|RejectsInvalidThresholdValue|LeavesExistingRuntimeDefaultsUntouched)$' -v
```

Expected: FAIL because the new SMTP and threshold fields do not exist yet.

- [ ] **Step 3: Implement config parsing and validation**

Update `internal/config/config.go` to extend `Config` and `LoadFromEnv`:

```go
// Add "sort" to the existing import list.

type Config struct {
	BaseURL             string
	AdminEmail          string
	AdminPassword       string
	PollInterval        time.Duration
	LookbackWindow      time.Duration
	RetentionWindow     time.Duration
	PageSize            int
	PenaltyEnabled      bool
	PenaltyAmount       float64
	PenaltyCurrency     string
	MatchCodes          []string
	SQLitePath          string
	HTTPTimeout         time.Duration
	MaxRetries          int
	RetryBackoff        time.Duration
	RetryBackoffMax     time.Duration
	LogLevel            string
	DryRun              bool
	SMTPEnabled         bool
	SMTPHost            string
	SMTPPort            int
	SMTPUsername        string
	SMTPPassword        string
	SMTPFromEmail       string
	SMTPFromName        string
	SMTPUseTLS          bool
	AlertThresholdLevels []int
	AlertEmailSubject    string
	AlertEmailTemplate   string
}

func LoadFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		BaseURL:              strings.TrimRight(strings.TrimSpace(getenv("SUB2API_BASE_URL")), "/"),
		AdminEmail:           strings.TrimSpace(getenv("SUB2API_ADMIN_EMAIL")),
		AdminPassword:        strings.TrimSpace(getenv("SUB2API_ADMIN_PASSWORD")),
		PollInterval:         durationEnv(getenv, "POLL_INTERVAL", 5*time.Second),
		LookbackWindow:       durationEnv(getenv, "LOOKBACK_WINDOW", 2*time.Minute),
		RetentionWindow:      durationEnv(getenv, "RETENTION_WINDOW", 7*24*time.Hour),
		PageSize:             intEnv(getenv, "PAGE_SIZE", 100),
		PenaltyEnabled:       boolEnv(getenv, "PENALTY_ENABLED", true),
		PenaltyAmount:        floatEnv(getenv, "PENALTY_AMOUNT", 1.0),
		PenaltyCurrency:      stringEnv(getenv, "PENALTY_CURRENCY", "USD"),
		MatchCodes:           splitCSV(stringEnv(getenv, "MATCH_CODES", "content_policy_violation,auto_suspected_policy_violation")),
		SQLitePath:           stringEnv(getenv, "SQLITE_PATH", "./data/punishment.db"),
		HTTPTimeout:          durationEnv(getenv, "HTTP_TIMEOUT", 10*time.Second),
		MaxRetries:           intEnv(getenv, "MAX_RETRIES", 5),
		RetryBackoff:         durationEnv(getenv, "RETRY_BACKOFF", 2*time.Second),
		RetryBackoffMax:      durationEnv(getenv, "RETRY_BACKOFF_MAX", 60*time.Second),
		LogLevel:             stringEnv(getenv, "LOG_LEVEL", "info"),
		DryRun:               boolEnv(getenv, "DRY_RUN", false),
		SMTPEnabled:          boolEnv(getenv, "SMTP_ENABLED", false),
		SMTPHost:             strings.TrimSpace(getenv("SMTP_HOST")),
		SMTPPort:             intEnv(getenv, "SMTP_PORT", 587),
		SMTPUsername:         strings.TrimSpace(getenv("SMTP_USERNAME")),
		SMTPPassword:         strings.TrimSpace(getenv("SMTP_PASSWORD")),
		SMTPFromEmail:        strings.TrimSpace(getenv("SMTP_FROM_EMAIL")),
		SMTPFromName:         stringEnv(getenv, "SMTP_FROM_NAME", "Sub2API Punishment"),
		SMTPUseTLS:           boolEnv(getenv, "SMTP_USE_TLS", true),
		AlertEmailSubject:    stringEnv(getenv, "ALERT_EMAIL_SUBJECT", "[{{from_name}}] 账户处罚提醒"),
		AlertEmailTemplate:   strings.TrimSpace(getenv("ALERT_EMAIL_TEMPLATE")),
	}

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

func intCSVEnv(raw string) ([]int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) == 1 && strings.TrimSpace(parts[0]) == "" {
		return nil, nil
	}
	seen := map[int]struct{}{}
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
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/config -run 'TestLoadFromEnv(AlertConfigDefaultsDisabled|ParsesSortedUniqueThresholds|RejectsEnabledSMTPWithoutThresholds|RejectsInvalidThresholdValue|LeavesExistingRuntimeDefaultsUntouched)$' -v
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "feat: add smtp alert configuration"
```

## Task 2: Add Sub2API Admin User Email Lookup

**Files:**
- Modify: `internal/sub2api/client.go`
- Modify: `internal/sub2api/client_test.go`

- [ ] **Step 1: Write the failing user lookup test**

```go
func TestClientGetUserReturnsPrimaryEmail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"access_token":"access-token","token_type":"Bearer"}}`))
		case "/api/v1/admin/users/42":
			if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
				t.Fatalf("Authorization = %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"id":42,"email":"user@example.com","username":"demo"}}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "admin@example.com", "secret", 5*time.Second)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

	user, err := client.GetUser(context.Background(), 42)
	if err != nil {
		t.Fatalf("GetUser returned error: %v", err)
	}
	if user.Email != "user@example.com" {
		t.Fatalf("Email = %q, want user@example.com", user.Email)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/sub2api -run TestClientGetUserReturnsPrimaryEmail -v
```

Expected: FAIL because `GetUser` and the user DTO do not exist yet.

- [ ] **Step 3: Implement the minimal user lookup**

Add this to `internal/sub2api/client.go`:

```go
type User struct {
	ID       int64  `json:"id"`
	Email    string `json:"email"`
	Username string `json:"username"`
}

func (c *Client) GetUser(ctx context.Context, id int64) (User, error) {
	var out detailEnvelope[User]
	err := c.get(ctx, fmt.Sprintf("/api/v1/admin/users/%d", id), nil, &out)
	return out.Data, err
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/sub2api -run TestClientGetUserReturnsPrimaryEmail -v
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/sub2api/client.go internal/sub2api/client_test.go
git commit -m "feat: add sub2api admin user lookup"
```

## Task 3: Extend SQLite Store For Alert State

**Files:**
- Modify: `internal/state/store.go`
- Modify: `internal/state/store_test.go`

- [ ] **Step 1: Write the failing alert store tests**

```go
func TestStoreAlertLifecycleAndLookup(t *testing.T) {
	store, err := Open("file:test-alert-store-1?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	record := AlertRecord{
		UserID:       42,
		Threshold:    3,
		PenaltyCount: 3,
		Email:        "user@example.com",
		Status:       AlertStatusPending,
	}
	if err := store.UpsertAlert(context.Background(), record); err != nil {
		t.Fatalf("UpsertAlert returned error: %v", err)
	}

	got, ok, err := store.GetAlert(context.Background(), 42, 3)
	if err != nil || !ok {
		t.Fatalf("GetAlert = (%+v, %t, %v), want hit", got, ok, err)
	}
	if got.Email != "user@example.com" {
		t.Fatalf("Email = %q, want user@example.com", got.Email)
	}
}

func TestStoreCountPenalizedByUserSince(t *testing.T) {
	store, err := Open("file:test-alert-store-2?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	if err := store.UpsertDetected(context.Background(), Record{
		PenaltyKey:    "a",
		UserID:        7,
		Status:        StatusDetected,
		PenaltyAmount: 1,
	}); err != nil {
		t.Fatalf("UpsertDetected returned error: %v", err)
	}
	if err := store.MarkPenalized(context.Background(), "a"); err != nil {
		t.Fatalf("MarkPenalized returned error: %v", err)
	}
	if err := store.UpsertDetected(context.Background(), Record{
		PenaltyKey:    "b",
		UserID:        7,
		Status:        StatusDetected,
		PenaltyAmount: 1,
	}); err != nil {
		t.Fatalf("UpsertDetected returned error: %v", err)
	}
	if err := store.MarkPenalized(context.Background(), "b"); err != nil {
		t.Fatalf("MarkPenalized returned error: %v", err)
	}

	count, err := store.CountPenalizedByUserSince(context.Background(), 7, time.Unix(0, 0).UTC())
	if err != nil {
		t.Fatalf("CountPenalizedByUserSince returned error: %v", err)
	}
	if count != 2 {
		t.Fatalf("CountPenalizedByUserSince = %d, want 2", count)
	}
}

func TestStorePruneOlderThanRemovesAlertRows(t *testing.T) {
	store, err := Open("file:test-alert-store-3?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	if err := store.UpsertAlert(context.Background(), AlertRecord{
		UserID:       9,
		Threshold:    5,
		PenaltyCount: 5,
		Email:        "user@example.com",
		Status:       AlertStatusSent,
	}); err != nil {
		t.Fatalf("UpsertAlert returned error: %v", err)
	}
	if _, err := store.db.Exec(`UPDATE alert_records SET updated_at = '2000-01-01T00:00:00Z' WHERE user_id = 9 AND threshold = 5`); err != nil {
		t.Fatalf("update alert timestamp: %v", err)
	}

	if err := store.PruneOlderThan(context.Background(), time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("PruneOlderThan returned error: %v", err)
	}

	if _, ok, err := store.GetAlert(context.Background(), 9, 5); err != nil || ok {
		t.Fatalf("GetAlert after prune = (%t, %v), want pruned", ok, err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/state -run 'TestStore(AlertLifecycleAndLookup|CountPenalizedByUserSince|PruneOlderThanRemovesAlertRows)$' -v
```

Expected: FAIL because `AlertRecord`, alert methods, and the second table do not exist yet.

- [ ] **Step 3: Implement alert schema and query methods**

Update `internal/state/store.go` with alert types and store methods:

```go
const (
	AlertStatusPending             = "pending"
	AlertStatusSent                = "sent"
	AlertStatusSkippedMissingEmail = "skipped_missing_email"
	AlertStatusFailedRetryable     = "failed_retryable"
	AlertStatusFailedPermanent     = "failed_permanent"
)

type AlertRecord struct {
	UserID       int64
	Threshold    int
	PenaltyCount int
	Email        string
	Status       string
	LastError    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (s *Store) init() error {
	_, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS audit_records (
			penalty_key TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL DEFAULT 0,
			ops_error_id INTEGER NOT NULL DEFAULT 0,
			client_request_id TEXT NOT NULL DEFAULT '',
			request_id TEXT NOT NULL DEFAULT '',
			violation_code TEXT NOT NULL DEFAULT '',
			penalty_amount REAL NOT NULL DEFAULT 0,
			status TEXT NOT NULL,
			idempotency_key TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS alert_records (
			user_id INTEGER NOT NULL,
			threshold INTEGER NOT NULL,
			penalty_count INTEGER NOT NULL DEFAULT 0,
			email TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			last_error TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (user_id, threshold)
		)
	`)
	return err
}

func (s *Store) UpsertAlert(ctx context.Context, record AlertRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO alert_records (
			user_id, threshold, penalty_count, email, status, last_error
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, threshold) DO UPDATE SET
			penalty_count = excluded.penalty_count,
			email = excluded.email,
			status = excluded.status,
			last_error = excluded.last_error,
			updated_at = CURRENT_TIMESTAMP
	`, record.UserID, record.Threshold, record.PenaltyCount, record.Email, record.Status, record.LastError)
	return err
}

func (s *Store) GetAlert(ctx context.Context, userID int64, threshold int) (AlertRecord, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT user_id, threshold, penalty_count, email, status, last_error, created_at, updated_at
		  FROM alert_records
		 WHERE user_id = ? AND threshold = ?
	`, userID, threshold)
	var record AlertRecord
	err := row.Scan(&record.UserID, &record.Threshold, &record.PenaltyCount, &record.Email, &record.Status, &record.LastError, &record.CreatedAt, &record.UpdatedAt)
	if err == sql.ErrNoRows {
		return AlertRecord{}, false, nil
	}
	return record, err == nil, err
}

func (s *Store) CountPenalizedByUserSince(ctx context.Context, userID int64, since time.Time) (int, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		  FROM audit_records
		 WHERE user_id = ? AND status = ? AND updated_at >= ?
	`, userID, StatusPenalized, since.UTC().Format(time.RFC3339Nano))
	var count int
	err := row.Scan(&count)
	return count, err
}

func (s *Store) PruneOlderThan(ctx context.Context, cutoff time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM audit_records WHERE updated_at < ?`, cutoff.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM alert_records WHERE updated_at < ?`, cutoff.UTC().Format(time.RFC3339Nano))
	return err
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/state -run 'TestStore(AlertLifecycleAndLookup|CountPenalizedByUserSince|PruneOlderThanRemovesAlertRows)$' -v
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/state/store.go internal/state/store_test.go
git commit -m "feat: add alert state storage"
```

## Task 4: Build SMTP Threshold Notifier

**Files:**
- Create: `internal/alert/notifier.go`
- Create: `internal/alert/notifier_test.go`

- [ ] **Step 1: Write the failing notifier tests**

```go
package alert

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

func TestNotifierSendsHighestEligibleThresholdOnce(t *testing.T) {
	store := &stubStore{
		count: 5,
		alerts: map[string]state.AlertRecord{
			"42:3": {UserID: 42, Threshold: 3, Status: state.AlertStatusSent},
		},
	}
	sender := &stubSender{}
	users := &stubUsers{user: sub2api.User{ID: 42, Email: "user@example.com"}}

	n := Notifier{
		Enabled:    true,
		Thresholds: []int{3, 5, 10},
		Store:      store,
		Users:      users,
		Sender:     sender,
		Now:        func() time.Time { return time.Unix(120, 0).UTC() },
		Window:     7 * 24 * time.Hour,
		Subject:    "[{{from_name}}] 账户处罚提醒",
	}

	if err := n.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 0.3, Currency: "USD"}); err != nil {
		t.Fatalf("AfterPenalized returned error: %v", err)
	}
	if sender.calls != 1 {
		t.Fatalf("sender.calls = %d, want 1", sender.calls)
	}
	if sender.lastTo != "user@example.com" {
		t.Fatalf("sender.lastTo = %q, want user@example.com", sender.lastTo)
	}
	if got := store.alerts["42:5"].Status; got != state.AlertStatusSent {
		t.Fatalf("alert status = %q, want sent", got)
	}
}

func TestNotifierSkipsMissingEmailWithoutFailing(t *testing.T) {
	store := &stubStore{count: 3, alerts: map[string]state.AlertRecord{}}
	n := Notifier{
		Enabled:    true,
		Thresholds: []int{3},
		Store:      store,
		Users:      &stubUsers{user: sub2api.User{ID: 42}},
		Sender:     &stubSender{},
		Now:        func() time.Time { return time.Unix(120, 0).UTC() },
		Window:     24 * time.Hour,
		Subject:    "subject",
	}

	if err := n.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1, Currency: "USD"}); err != nil {
		t.Fatalf("AfterPenalized returned error: %v", err)
	}
	if got := store.alerts["42:3"].Status; got != state.AlertStatusSkippedMissingEmail {
		t.Fatalf("alert status = %q, want skipped_missing_email", got)
	}
}

func TestNotifierMarksRetryableAndPermanentFailures(t *testing.T) {
	cases := []struct {
		name       string
		sendErr    error
		wantStatus string
	}{
		{name: "retryable", sendErr: errors.New("smtp 421 temporary failure"), wantStatus: state.AlertStatusFailedRetryable},
		{name: "permanent", sendErr: errors.New("smtp 550 invalid recipient"), wantStatus: state.AlertStatusFailedPermanent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubStore{count: 3, alerts: map[string]state.AlertRecord{}}
			n := Notifier{
				Enabled:    true,
				Thresholds: []int{3},
				Store:      store,
				Users:      &stubUsers{user: sub2api.User{ID: 42, Email: "user@example.com"}},
				Sender:     &stubSender{err: tc.sendErr},
				Now:        func() time.Time { return time.Unix(120, 0).UTC() },
				Window:     24 * time.Hour,
				Subject:    "subject",
			}

			if err := n.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1, Currency: "USD"}); err != nil {
				t.Fatalf("AfterPenalized returned error: %v", err)
			}
			if got := store.alerts["42:3"].Status; got != tc.wantStatus {
				t.Fatalf("alert status = %q, want %q", got, tc.wantStatus)
			}
		})
	}
}

type stubStore struct {
	count  int
	alerts map[string]state.AlertRecord
}

func (s *stubStore) CountPenalizedByUserSince(context.Context, int64, time.Time) (int, error) {
	return s.count, nil
}

func (s *stubStore) GetAlert(_ context.Context, userID int64, threshold int) (state.AlertRecord, bool, error) {
	record, ok := s.alerts[alertKey(userID, threshold)]
	return record, ok, nil
}

func (s *stubStore) UpsertAlert(_ context.Context, record state.AlertRecord) error {
	if s.alerts == nil {
		s.alerts = map[string]state.AlertRecord{}
	}
	s.alerts[alertKey(record.UserID, record.Threshold)] = record
	return nil
}

type stubUsers struct {
	user sub2api.User
	err  error
}

func (s *stubUsers) GetUser(context.Context, int64) (sub2api.User, error) {
	return s.user, s.err
}

type stubSender struct {
	calls  int
	lastTo string
	err    error
}

func (s *stubSender) Send(_ context.Context, msg Message) error {
	s.calls++
	s.lastTo = msg.To
	return s.err
}

func alertKey(userID int64, threshold int) string {
	return fmt.Sprintf("%d:%d", userID, threshold)
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/alert -run 'TestNotifier(SendsHighestEligibleThresholdOnce|SkipsMissingEmailWithoutFailing|MarksRetryableAndPermanentFailures)$' -v
```

Expected: FAIL because the new package does not exist yet.

- [ ] **Step 3: Implement notifier and SMTP sender**

Create `internal/alert/notifier.go`:

```go
package alert

import (
	"context"
	"fmt"
	"net/smtp"
	"strings"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type Event struct {
	UserID        int64
	PenaltyAmount float64
	Currency      string
}

type Store interface {
	CountPenalizedByUserSince(context.Context, int64, time.Time) (int, error)
	GetAlert(context.Context, int64, int) (state.AlertRecord, bool, error)
	UpsertAlert(context.Context, state.AlertRecord) error
}

type UserLookup interface {
	GetUser(context.Context, int64) (sub2api.User, error)
}

type Sender interface {
	Send(context.Context, Message) error
}

type Message struct {
	To      string
	Subject string
	Body    string
}

type Notifier struct {
	Enabled    bool
	Thresholds []int
	Window     time.Duration
	Subject    string
	Template   string
	Store      Store
	Users      UserLookup
	Sender     Sender
	Now        func() time.Time
}

func (n Notifier) AfterPenalized(ctx context.Context, event Event) error {
	if !n.Enabled || len(n.Thresholds) == 0 || n.Store == nil || n.Users == nil || n.Sender == nil {
		return nil
	}
	now := time.Now().UTC()
	if n.Now != nil {
		now = n.Now().UTC()
	}
	since := now.Add(-n.Window)
	count, err := n.Store.CountPenalizedByUserSince(ctx, event.UserID, since)
	if err != nil {
		return err
	}
	threshold, ok, err := n.pickThreshold(ctx, event.UserID, count)
	if err != nil || !ok {
		return err
	}
	user, err := n.Users.GetUser(ctx, event.UserID)
	if err != nil {
		return n.Store.UpsertAlert(ctx, state.AlertRecord{
			UserID:       event.UserID,
			Threshold:    threshold,
			PenaltyCount: count,
			Status:       classifyLookupError(err),
			LastError:    err.Error(),
		})
	}
	if strings.TrimSpace(user.Email) == "" {
		return n.Store.UpsertAlert(ctx, state.AlertRecord{
			UserID:       event.UserID,
			Threshold:    threshold,
			PenaltyCount: count,
			Status:       state.AlertStatusSkippedMissingEmail,
		})
	}
	body := renderBody(defaultTemplate(n.Template), event.UserID, count, threshold, event.PenaltyAmount, event.Currency, n.Window)
	sendErr := n.Sender.Send(ctx, Message{To: user.Email, Subject: n.Subject, Body: body})
	status := state.AlertStatusSent
	lastError := ""
	if sendErr != nil {
		status = classifySendError(sendErr)
		lastError = sendErr.Error()
	}
	return n.Store.UpsertAlert(ctx, state.AlertRecord{
		UserID:       event.UserID,
		Threshold:    threshold,
		PenaltyCount: count,
		Email:        user.Email,
		Status:       status,
		LastError:    lastError,
	})
}

func (n Notifier) pickThreshold(ctx context.Context, userID int64, count int) (int, bool, error) {
	for i := len(n.Thresholds) - 1; i >= 0; i-- {
		threshold := n.Thresholds[i]
		if count < threshold {
			continue
		}
		record, exists, err := n.Store.GetAlert(ctx, userID, threshold)
		if err != nil {
			return 0, false, err
		}
		if !exists {
			return threshold, true, nil
		}
		switch record.Status {
		case state.AlertStatusSent, state.AlertStatusFailedPermanent:
			return 0, false, nil
		default:
			return threshold, true, nil
		}
	}
	return 0, false, nil
}

func classifyLookupError(err error) string {
	if strings.Contains(strings.ToLower(err.Error()), "status 4") {
		return state.AlertStatusFailedPermanent
	}
	return state.AlertStatusFailedRetryable
}

func classifySendError(err error) string {
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, " 5") || strings.Contains(lower, "invalid recipient") || strings.Contains(lower, "auth") {
		return state.AlertStatusFailedPermanent
	}
	return state.AlertStatusFailedRetryable
}

func defaultTemplate(raw string) string {
	if strings.TrimSpace(raw) != "" {
		return raw
	}
	return "User {{user_id}} has reached {{penalty_count}} successful policy punishments within {{window}}. This crossed threshold {{threshold}}."
}

func renderBody(tpl string, userID int64, count, threshold int, amount float64, currency string, window time.Duration) string {
	replacer := strings.NewReplacer(
		"{{from_name}}", strings.TrimSpace(fromName),
		"{{user_id}}", fmt.Sprintf("%d", userID),
		"{{penalty_count}}", fmt.Sprintf("%d", count),
		"{{threshold}}", fmt.Sprintf("%d", threshold),
		"{{penalty_amount}}", fmt.Sprintf("%.2f", amount),
		"{{currency}}", currency,
		"{{window}}", window.String(),
	)
	return replacer.Replace(tpl)
}

type SMTPSender struct {
	Addr     string
	Host     string
	Username string
	Password string
	From     string
	UseTLS   bool
}

func (s SMTPSender) Send(ctx context.Context, msg Message) error {
	headers := []string{
		"To: " + msg.To,
		"Subject: " + msg.Subject,
		"MIME-Version: 1.0",
		`Content-Type: text/plain; charset="UTF-8"`,
		"",
		msg.Body,
	}
	var auth smtp.Auth
	if s.Username != "" {
		auth = smtp.PlainAuth("", s.Username, s.Password, s.Host)
	}
	payload := []byte(strings.Join(headers, "\r\n"))
	if s.UseTLS {
		return smtp.SendMail(s.Addr, auth, s.From, []string{msg.To}, payload)
	}
	client, err := smtp.Dial(s.Addr)
	if err != nil {
		return err
	}
	defer client.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = client.Text.Conn.SetDeadline(deadline)
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(s.From); err != nil {
		return err
	}
	if err := client.Rcpt(msg.To); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(payload); err != nil {
		_ = writer.Close()
		return err
	}
	return writer.Close()
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/alert -run 'TestNotifier(SendsHighestEligibleThresholdOnce|SkipsMissingEmailWithoutFailing|MarksRetryableAndPermanentFailures)$' -v
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/alert/notifier.go internal/alert/notifier_test.go
git commit -m "feat: add smtp threshold notifier"
```

## Task 5: Integrate Alerts Into The Runner

**Files:**
- Modify: `internal/app/types.go`
- Modify: `internal/app/run.go`
- Modify: `internal/app/run_test.go`
- Modify: `cmd/sub2api-punishment/main.go`

- [ ] **Step 1: Write the failing runner integration tests**

```go
func TestRunOnceSendsAlertOnlyAfterSuccessfulPenalty(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorDetail: `{"error":{"code":"content_policy_violation"}}`},
		},
	}
	alerts := &stubNotifier{}
	store := newMemoryStore()

	runner := Runner{
		Config: Config{
			PollInterval:         5 * time.Second,
			LookbackWindow:       2 * time.Minute,
			RetentionWindow:      7 * 24 * time.Hour,
			PageSize:             100,
			PenaltyEnabled:       true,
			PenaltyAmount:        0.3,
			MatchCodes:           []string{"content_policy_violation"},
			DryRun:               false,
			AlertThresholdLevels: []int{3, 5, 10},
			AlertEnabled:         true,
			PenaltyCurrency:      "USD",
		},
		Client:   client,
		Store:    store,
		Notifier: alerts,
		Now:      func() time.Time { return time.Unix(120, 0).UTC() },
	}

	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if alerts.calls != 1 {
		t.Fatalf("alerts.calls = %d, want 1", alerts.calls)
	}
	if alerts.last.UserID != 42 {
		t.Fatalf("alert user_id = %d, want 42", alerts.last.UserID)
	}
}

func TestRunOnceDoesNotFailWhenAlertSideEffectFails(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorDetail: `{"error":{"code":"content_policy_violation"}}`},
		},
	}
	runner := Runner{
		Config: Config{
			PollInterval:         5 * time.Second,
			LookbackWindow:       2 * time.Minute,
			RetentionWindow:      7 * 24 * time.Hour,
			PageSize:             100,
			PenaltyEnabled:       true,
			PenaltyAmount:        0.3,
			MatchCodes:           []string{"content_policy_violation"},
			DryRun:               false,
			AlertThresholdLevels: []int{3},
			AlertEnabled:         true,
			PenaltyCurrency:      "USD",
		},
		Client:   client,
		Store:    newMemoryStore(),
		Notifier: &stubNotifier{err: errors.New("smtp down")},
		Now:      func() time.Time { return time.Unix(120, 0).UTC() },
	}

	summary, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if summary.Penalized != 1 {
		t.Fatalf("Penalized = %d, want 1", summary.Penalized)
	}
}

type stubNotifier struct {
	calls int
	last  alert.Event
	err   error
}

func (s *stubNotifier) AfterPenalized(_ context.Context, event alert.Event) error {
	s.calls++
	s.last = event
	return s.err
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/app -run 'TestRunOnce(SendsAlertOnlyAfterSuccessfulPenalty|DoesNotFailWhenAlertSideEffectFails)$' -v
```

Expected: FAIL because runner config and notifier hooks do not exist yet.

- [ ] **Step 3: Integrate notifier into runner and main**

Update `internal/app/types.go`:

```go
// Add this import to internal/app/types.go and internal/app/run.go:
// "sub2api-punishment/internal/alert"

type Config struct {
	PollInterval         time.Duration
	LookbackWindow       time.Duration
	RetentionWindow      time.Duration
	PageSize             int
	PenaltyEnabled       bool
	PenaltyAmount        float64
	PenaltyCurrency      string
	MatchCodes           []string
	DryRun               bool
	AlertEnabled         bool
	AlertThresholdLevels []int
}

type Notifier interface {
	AfterPenalized(context.Context, alert.Event) error
}
```

Update the success path in `internal/app/run.go`:

```go
if err := r.Store.MarkPenalized(ctx, penaltyKey); err != nil {
	return summary, err
}
r.logf("event=penalized user_id=%d amount=%.2f code=%s client_request_id=%s request_id=%s ops_error_id=%d at=%s\n",
	userID, r.Config.PenaltyAmount, code, detail.ClientRequestID, detail.RequestID, detail.ID, now.Format(time.RFC3339))
summary.Penalized++

if r.Notifier != nil && r.Config.AlertEnabled && len(r.Config.AlertThresholdLevels) > 0 {
	if err := r.Notifier.AfterPenalized(ctx, alert.Event{
		UserID:        userID,
		PenaltyAmount: r.Config.PenaltyAmount,
		Currency:      r.Config.PenaltyCurrency,
	}); err != nil {
		r.logf("event=alert_failed user_id=%d status=runner_hook error=%q\n", userID, err.Error())
	}
}
```

Wire the notifier in `cmd/sub2api-punishment/main.go`:

```go
notifier := alert.Notifier{
	Enabled:    cfg.SMTPEnabled,
	Thresholds: cfg.AlertThresholdLevels,
	Window:     cfg.RetentionWindow,
	Subject:    cfg.AlertEmailSubject,
	Template:   cfg.AlertEmailTemplate,
	Store:      store,
	Users:      client,
	Sender: alert.SMTPSender{
		Addr:     net.JoinHostPort(cfg.SMTPHost, strconv.Itoa(cfg.SMTPPort)),
		Host:     cfg.SMTPHost,
		Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFromEmail,
		UseTLS:   cfg.SMTPUseTLS,
	},
}

runner := app.Runner{
	Config: app.Config{
		PollInterval:         cfg.PollInterval,
		LookbackWindow:       cfg.LookbackWindow,
		RetentionWindow:      cfg.RetentionWindow,
		PageSize:             cfg.PageSize,
		PenaltyEnabled:       cfg.PenaltyEnabled,
		PenaltyAmount:        cfg.PenaltyAmount,
		PenaltyCurrency:      cfg.PenaltyCurrency,
		MatchCodes:           cfg.MatchCodes,
		DryRun:               cfg.DryRun,
		AlertEnabled:         cfg.SMTPEnabled,
		AlertThresholdLevels: cfg.AlertThresholdLevels,
	},
	Client:   client,
	Store:    store,
	Notifier: notifier,
	Log:      os.Stdout,
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/app -run 'TestRunOnce(SendsAlertOnlyAfterSuccessfulPenalty|DoesNotFailWhenAlertSideEffectFails)$' -v
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/app/types.go internal/app/run.go internal/app/run_test.go cmd/sub2api-punishment/main.go
git commit -m "feat: trigger smtp alerts after penalties"
```

## Task 6: Document, Verify, And Stabilize

**Files:**
- Modify: `README.md`
- Test: `internal/config/config_test.go`
- Test: `internal/sub2api/client_test.go`
- Test: `internal/state/store_test.go`
- Test: `internal/alert/notifier_test.go`
- Test: `internal/app/run_test.go`

- [ ] **Step 1: Update README with SMTP alert configuration**

Add this block to `README.md` under configuration:

```md
- `SMTP_ENABLED`：是否启用处罚阈值邮件提醒，默认 `false`
- `SMTP_HOST`：SMTP 主机
- `SMTP_PORT`：SMTP 端口，默认 `587`
- `SMTP_USERNAME`：SMTP 用户名，可选
- `SMTP_PASSWORD`：SMTP 密码，可选
- `SMTP_FROM_EMAIL`：发件邮箱
- `SMTP_FROM_NAME`：发件人名称，默认 `Sub2API Punishment`
- `SMTP_USE_TLS`：是否启用 TLS，默认 `true`
- `ALERT_THRESHOLD_LEVELS`：处罚提醒阈值，逗号分隔，例如 `3,5,10`
- `ALERT_EMAIL_SUBJECT`：统一邮件主题，默认 `[{{from_name}}] 账户处罚提醒`
- `ALERT_EMAIL_TEMPLATE`：统一邮件正文模板，可留空使用内置中文模板，支持 `{{from_name}}`、`{{user_id}}`、`{{penalty_count}}`、`{{threshold}}`、`{{penalty_amount}}`、`{{currency}}`、`{{window}}`
```

Add this rollout example:

```bash
SMTP_ENABLED=true
SMTP_HOST=smtp.example.com
SMTP_PORT=587
SMTP_USERNAME=mailer@example.com
SMTP_PASSWORD=secret
SMTP_FROM_EMAIL=mailer@example.com
ALERT_THRESHOLD_LEVELS=3,5,10
```

Add this behavior note:

```md
邮件只在本地 SQLite 中 `status=penalized` 的成功扣款累计达到阈值时触发，
统计窗口跟随 `RETENTION_WINDOW`。每个用户在同一窗口内同一阈值只发送一次。
```

- [ ] **Step 2: Run targeted tests for all touched packages**

Run:

```bash
go test ./internal/config ./internal/sub2api ./internal/state ./internal/alert ./internal/app -v
```

Expected: PASS for all touched packages.

- [ ] **Step 3: Run the full suite**

Run:

```bash
go test ./cmd/sub2api-punishment ./internal/app ./internal/alert ./internal/config ./internal/policy ./internal/state ./internal/sub2api
```

Expected: PASS with all packages green.

- [ ] **Step 4: Inspect the final diff**

Run:

```bash
git diff --stat
git diff -- internal/config/config.go internal/sub2api/client.go internal/state/store.go internal/alert/notifier.go internal/app/run.go README.md
```

Expected:

- A new `internal/alert` package
- Config additions for SMTP and thresholds
- State changes for `alert_records`
- Runner integration after successful penalties
- README updated with SMTP rollout guidance

- [ ] **Step 5: Commit**

```bash
git add README.md internal/config/config.go internal/config/config_test.go internal/sub2api/client.go internal/sub2api/client_test.go internal/state/store.go internal/state/store_test.go internal/alert/notifier.go internal/alert/notifier_test.go internal/app/types.go internal/app/run.go internal/app/run_test.go cmd/sub2api-punishment/main.go
git commit -m "docs: add smtp alert rollout guidance"
```

## Self-Review

Spec coverage check:

- SMTP env configuration is covered by Task 1.
- Existing Sub2API admin user lookup is covered by Task 2.
- Local alert state, penalized counting, and retention alignment are covered by Task 3.
- Threshold selection, unified template rendering, missing-email skip behavior, and retryable/permanent classification are covered by Task 4.
- Triggering only after successful `status=penalized` is covered by Task 5.
- README and end-to-end verification are covered by Task 6.

Placeholder scan:

- No `TBD`, `TODO`, “similar to”, or abstract “add tests later” instructions remain.
- Every task includes explicit files, code snippets, commands, and expected outcomes.

Type consistency check:

- Config names are consistent across `internal/config`, `internal/app`, and `cmd/sub2api-punishment/main.go`.
- Alert state uses `state.AlertRecord` and `state.AlertStatus*` consistently.
- Runner integration uses `Notifier.AfterPenalized(context.Context, alert.Event)`.
