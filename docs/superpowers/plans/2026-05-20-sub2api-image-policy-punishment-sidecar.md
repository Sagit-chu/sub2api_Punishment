# Sub2API Image Policy Punishment Sidecar Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a standalone Go sidecar that polls Sub2API upstream error APIs, confirms explicit image policy violations, deducts a fixed penalty once per downstream request, and stores durable local audit state.

**Architecture:** The sidecar is a small Go CLI with four core layers: config loading, Sub2API Admin API client, SQLite-backed audit store, and an application runner that polls, classifies, deduplicates, penalizes, and retries. The first version uses Go stdlib for HTTP and process control, `database/sql` with `modernc.org/sqlite` for local state, and TDD for every behavior that can accidentally double-charge or misclassify a request.

**Tech Stack:** Go 1.25, stdlib `net/http`, stdlib `flag`, stdlib `testing`/`httptest`, `database/sql`, `modernc.org/sqlite`

---

## Preflight

Before Task 1, make the workspace usable for iterative commits.

Run:

```bash
git init
go version
```

Expected:

- `Initialized empty Git repository ...` if `.git` does not exist yet
- `go version go1.25...`

## File Structure

Planned project layout:

- Create: `go.mod`
  Responsibility: declare the standalone Go module and runtime dependencies.
- Create: `cmd/sub2api-punishment/main.go`
  Responsibility: subcommand entrypoint for `daemon`, `once`, `replay`, and `list-failed`.
- Create: `internal/config/config.go`
  Responsibility: parse and validate environment configuration with stable defaults.
- Create: `internal/config/config_test.go`
  Responsibility: lock config validation and default behavior.
- Create: `internal/policy/classifier.go`
  Responsibility: exact-code violation detection, penalty key derivation, and note formatting.
- Create: `internal/policy/classifier_test.go`
  Responsibility: prevent fuzzy matches and dedupe-key regressions.
- Create: `internal/state/store.go`
  Responsibility: SQLite schema, durable audit state, idempotent record updates, retry listing.
- Create: `internal/state/store_test.go`
  Responsibility: verify schema creation and state transitions against an in-memory SQLite database.
- Create: `internal/sub2api/client.go`
  Responsibility: list upstream errors, fetch details, fetch fallback system logs, and deduct user balance.
- Create: `internal/sub2api/client_test.go`
  Responsibility: pin HTTP request/response behavior and response envelope decoding.
- Create: `internal/app/types.go`
  Responsibility: shared orchestration types and narrow interfaces between runner, client, and store.
- Create: `internal/app/run.go`
  Responsibility: implement poll cycle, replay, dry-run handling, retry handling, and daemon loop.
- Create: `internal/app/run_test.go`
  Responsibility: verify single-penalty semantics, dry-run semantics, fallback evidence capture, and retry state behavior.
- Create: `README.md`
  Responsibility: usage, env vars, runtime modes, and rollout instructions.

## Task 1: Bootstrap Module And Config

**Files:**
- Create: `go.mod`
- Create: `cmd/sub2api-punishment/main.go`
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

- [ ] **Step 1: Write the failing config test**

```go
package config

import (
	"testing"
	"time"
)

func TestLoadFromEnvRequiresBaseURLAndAPIKey(t *testing.T) {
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
		case "SUB2API_ADMIN_API_KEY":
			return "sk-admin"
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
	if cfg.DryRun {
		t.Fatal("DryRun should default to false and be enabled explicitly during rollout")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/config -run TestLoadFromEnv -v
```

Expected: FAIL with package or symbol errors because `internal/config` does not exist yet.

- [ ] **Step 3: Write minimal implementation**

`go.mod`

```go
module sub2api-punishment

go 1.25.0
```

`internal/config/config.go`

```go
package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BaseURL        string
	AdminAPIKey    string
	PollInterval   time.Duration
	LookbackWindow time.Duration
	PageSize       int

	PenaltyEnabled bool
	PenaltyAmount  float64
	PenaltyCurrency string
	MatchCodes     []string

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
		AdminAPIKey:     strings.TrimSpace(getenv("SUB2API_ADMIN_API_KEY")),
		PollInterval:    durationEnv(getenv, "POLL_INTERVAL", 5*time.Second),
		LookbackWindow:  durationEnv(getenv, "LOOKBACK_WINDOW", 2*time.Minute),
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
	case cfg.AdminAPIKey == "":
		return Config{}, errors.New("SUB2API_ADMIN_API_KEY is required")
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
```

`cmd/sub2api-punishment/main.go`

```go
package main

import (
	"fmt"
	"os"

	"sub2api-punishment/internal/config"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sub2api-punishment <daemon|once|replay|list-failed>")
		os.Exit(2)
	}

	cfg, err := config.LoadFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	fmt.Println(cfg.Usage())
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/config -run TestLoadFromEnv -v
go test ./...
```

Expected:

- `PASS` for `TestLoadFromEnvRequiresBaseURLAndAPIKey`
- `PASS` for `TestLoadFromEnvAppliesDefaults`
- package build succeeds with the bootstrap `main.go`

- [ ] **Step 5: Commit**

```bash
git add go.mod cmd/sub2api-punishment/main.go internal/config/config.go internal/config/config_test.go
git commit -m "feat: bootstrap sidecar config loading"
```

## Task 2: Add Exact-Match Policy Classification

**Files:**
- Create: `internal/policy/classifier.go`
- Test: `internal/policy/classifier_test.go`

- [ ] **Step 1: Write the failing classifier tests**

```go
package policy

import "testing"

func TestClassifyMatchesExactConfiguredCodes(t *testing.T) {
	code, ok := Classify(Detail{
		UpstreamErrorMessage: "blocked: content_policy_violation",
	}, []string{"content_policy_violation", "auto_suspected_policy_violation"})
	if !ok || code != "content_policy_violation" {
		t.Fatalf("Classify = (%q, %t), want content_policy_violation/true", code, ok)
	}
}

func TestClassifyDoesNotMatchGenericPolicyText(t *testing.T) {
	_, ok := Classify(Detail{
		UpstreamErrorDetail: "policy review required",
	}, []string{"content_policy_violation", "auto_suspected_policy_violation"})
	if ok {
		t.Fatal("expected generic policy text to be ignored")
	}
}

func TestBuildPenaltyKeyPrefersClientRequestID(t *testing.T) {
	key, ok := BuildPenaltyKey("creq-1", 42, "req-1")
	if !ok || key != "creq-1" {
		t.Fatalf("BuildPenaltyKey = (%q, %t), want creq-1/true", key, ok)
	}
}

func TestBuildPenaltyKeyFallsBackToUserAndRequestID(t *testing.T) {
	key, ok := BuildPenaltyKey("", 42, "req-1")
	if !ok || key != "42:req-1" {
		t.Fatalf("BuildPenaltyKey = (%q, %t), want 42:req-1/true", key, ok)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/policy -run 'TestClassify|TestBuildPenaltyKey' -v
```

Expected: FAIL because the `internal/policy` package does not exist yet.

- [ ] **Step 3: Write minimal implementation**

`internal/policy/classifier.go`

```go
package policy

import (
	"fmt"
	"strings"
)

type Detail struct {
	UpstreamErrorMessage string
	UpstreamErrorDetail  string
	UpstreamErrors       string
	Message              string
}

func Classify(detail Detail, matchCodes []string) (string, bool) {
	haystacks := []string{
		strings.TrimSpace(detail.UpstreamErrorMessage),
		strings.TrimSpace(detail.UpstreamErrorDetail),
		strings.TrimSpace(detail.UpstreamErrors),
		strings.TrimSpace(detail.Message),
	}
	for _, haystack := range haystacks {
		for _, code := range matchCodes {
			if haystack != "" && strings.Contains(haystack, strings.TrimSpace(code)) {
				return strings.TrimSpace(code), true
			}
		}
	}
	return "", false
}

func BuildPenaltyKey(clientRequestID string, userID int64, requestID string) (string, bool) {
	clientRequestID = strings.TrimSpace(clientRequestID)
	if clientRequestID != "" {
		return clientRequestID, true
	}
	requestID = strings.TrimSpace(requestID)
	if userID > 0 && requestID != "" {
		return fmt.Sprintf("%d:%s", userID, requestID), true
	}
	return "", false
}

func BuildPenaltyNote(code, clientRequestID, requestID string, opsErrorID int64) string {
	return fmt.Sprintf(
		"image policy violation; code=%s; client_request_id=%s; request_id=%s; ops_error_id=%d",
		strings.TrimSpace(code),
		strings.TrimSpace(clientRequestID),
		strings.TrimSpace(requestID),
		opsErrorID,
	)
}

func BuildIdempotencyKey(penaltyKey string) string {
	return "punishment:" + strings.TrimSpace(penaltyKey)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/policy -run 'TestClassify|TestBuildPenaltyKey' -v
go test ./...
```

Expected:

- exact-code tests pass
- generic policy text is ignored
- key building prefers `client_request_id`

- [ ] **Step 5: Commit**

```bash
git add internal/policy/classifier.go internal/policy/classifier_test.go
git commit -m "feat: add exact policy classifier helpers"
```

## Task 3: Create Durable SQLite Audit Store

**Files:**
- Modify: `go.mod`
- Create: `internal/state/store.go`
- Test: `internal/state/store_test.go`

- [ ] **Step 1: Write the failing store tests**

```go
package state

import (
	"context"
	"testing"
)

func TestStoreUpsertDetectedAndLookup(t *testing.T) {
	store, err := Open("file:test-store-1?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	record := Record{
		PenaltyKey:     "creq-1",
		UserID:         42,
		OpsErrorID:     99,
		ClientRequestID: "creq-1",
		RequestID:      "req-1",
		ViolationCode:  "content_policy_violation",
		PenaltyAmount:  1.25,
		Status:         StatusDetected,
		IdempotencyKey: "punishment:creq-1",
	}

	if err := store.UpsertDetected(context.Background(), record); err != nil {
		t.Fatalf("UpsertDetected returned error: %v", err)
	}

	got, ok, err := store.GetByPenaltyKey(context.Background(), "creq-1")
	if err != nil || !ok {
		t.Fatalf("GetByPenaltyKey = (%v, %t, %v), want hit", got, ok, err)
	}
	if got.ViolationCode != "content_policy_violation" {
		t.Fatalf("ViolationCode = %q, want content_policy_violation", got.ViolationCode)
	}
}

func TestStoreMarksPenalizedAndFailed(t *testing.T) {
	store, err := Open("file:test-store-2?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	record := Record{PenaltyKey: "creq-2", UserID: 7, Status: StatusDetected}
	if err := store.UpsertDetected(context.Background(), record); err != nil {
		t.Fatalf("UpsertDetected returned error: %v", err)
	}
	if err := store.MarkFailed(context.Background(), "creq-2", StatusFailedRetryable, "timeout"); err != nil {
		t.Fatalf("MarkFailed returned error: %v", err)
	}
	if err := store.MarkPenalized(context.Background(), "creq-2"); err != nil {
		t.Fatalf("MarkPenalized returned error: %v", err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/state -run TestStore -v
```

Expected: FAIL because the `internal/state` package and SQLite dependency do not exist yet.

- [ ] **Step 3: Write minimal implementation**

Run:

```bash
go get modernc.org/sqlite
go mod tidy
```

`internal/state/store.go`

```go
package state

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	StatusDetected          = "detected"
	StatusPenalizing        = "penalizing"
	StatusPenalized         = "penalized"
	StatusFailedRetryable   = "failed_retryable"
	StatusFailedPermanent   = "failed_permanent"
	StatusSkippedMissingID  = "skipped_missing_identity"
	StatusIgnoredNoExactHit = "ignored_unmatched_policy_text"
)

type Record struct {
	PenaltyKey      string
	UserID          int64
	OpsErrorID      int64
	ClientRequestID string
	RequestID       string
	ViolationCode   string
	PenaltyAmount   float64
	Status          string
	IdempotencyKey  string
	Notes           string
	LastError       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type Store struct {
	db *sql.DB
}

func Open(dsn string) (*Store, error) {
	if dsn != ":memory:" && !strings.Contains(dsn, "mode=memory") && !strings.HasPrefix(dsn, "file:") {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	store := &Store{db: db}
	if err := store.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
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
		)
	`)
	return err
}

func (s *Store) UpsertDetected(ctx context.Context, record Record) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_records (
			penalty_key, user_id, ops_error_id, client_request_id, request_id,
			violation_code, penalty_amount, status, idempotency_key, notes, last_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(penalty_key) DO UPDATE SET
			user_id = excluded.user_id,
			ops_error_id = excluded.ops_error_id,
			client_request_id = excluded.client_request_id,
			request_id = excluded.request_id,
			violation_code = excluded.violation_code,
			penalty_amount = excluded.penalty_amount,
			idempotency_key = excluded.idempotency_key,
			notes = excluded.notes,
			updated_at = CURRENT_TIMESTAMP
	`, record.PenaltyKey, record.UserID, record.OpsErrorID, record.ClientRequestID, record.RequestID,
		record.ViolationCode, record.PenaltyAmount, record.Status, record.IdempotencyKey, record.Notes, record.LastError)
	return err
}

func (s *Store) GetByPenaltyKey(ctx context.Context, penaltyKey string) (Record, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT penalty_key, user_id, ops_error_id, client_request_id, request_id,
		       violation_code, penalty_amount, status, idempotency_key, notes, last_error,
		       created_at, updated_at
		  FROM audit_records
		 WHERE penalty_key = ?
	`, penaltyKey)

	var record Record
	err := row.Scan(
		&record.PenaltyKey, &record.UserID, &record.OpsErrorID, &record.ClientRequestID, &record.RequestID,
		&record.ViolationCode, &record.PenaltyAmount, &record.Status, &record.IdempotencyKey, &record.Notes, &record.LastError,
		&record.CreatedAt, &record.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return Record{}, false, nil
	}
	return record, err == nil, err
}

func (s *Store) MarkPenalized(ctx context.Context, penaltyKey string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE audit_records
		   SET status = ?, last_error = '', updated_at = CURRENT_TIMESTAMP
		 WHERE penalty_key = ?
	`, StatusPenalized, penaltyKey)
	return err
}

func (s *Store) MarkFailed(ctx context.Context, penaltyKey, status, lastError string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE audit_records
		   SET status = ?, last_error = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE penalty_key = ?
	`, status, lastError, penaltyKey)
	return err
}

func (s *Store) ListFailed(ctx context.Context) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT penalty_key, user_id, ops_error_id, client_request_id, request_id,
		       violation_code, penalty_amount, status, idempotency_key, notes, last_error,
		       created_at, updated_at
		  FROM audit_records
		 WHERE status IN (?, ?)
		 ORDER BY updated_at ASC
	`, StatusFailedRetryable, StatusFailedPermanent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Record
	for rows.Next() {
		var record Record
		if err := rows.Scan(
			&record.PenaltyKey, &record.UserID, &record.OpsErrorID, &record.ClientRequestID, &record.RequestID,
			&record.ViolationCode, &record.PenaltyAmount, &record.Status, &record.IdempotencyKey, &record.Notes, &record.LastError,
			&record.CreatedAt, &record.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, record)
	}
	return out, rows.Err()
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/state -run TestStore -v
go test ./...
```

Expected:

- schema creation succeeds against the in-memory database
- detected records are readable by `penalty_key`
- failed and penalized state transitions succeed

- [ ] **Step 5: Commit**

```bash
git add go.mod go.sum internal/state/store.go internal/state/store_test.go
git commit -m "feat: add sqlite audit store"
```

## Task 4: Build The Sub2API Admin Client

**Files:**
- Create: `internal/sub2api/client.go`
- Test: `internal/sub2api/client_test.go`

- [ ] **Step 1: Write the failing client tests**

```go
package sub2api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientListUpstreamErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/admin/ops/upstream-errors" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "sk-admin" {
			t.Fatalf("x-api-key = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"items":[{"id":7,"message":"policy_violation","client_request_id":"creq-1","request_id":"req-1","user_id":42}],"total":1,"page":1,"page_size":100,"pages":1}}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "sk-admin", 5*time.Second)
	items, err := client.ListUpstreamErrors(context.Background(), Query{
		StartTime: time.Unix(0, 0).UTC(),
		EndTime:   time.Unix(60, 0).UTC(),
		Page:      1,
		PageSize:  100,
		Q:         "policy_violation",
		View:      "all",
	})
	if err != nil {
		t.Fatalf("ListUpstreamErrors returned error: %v", err)
	}
	if len(items) != 1 || items[0].ClientRequestID != "creq-1" {
		t.Fatalf("ListUpstreamErrors decoded %+v", items)
	}
}

func TestClientSubtractBalanceSendsIdempotencyKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/admin/users/42/balance" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Idempotency-Key"); got != "punishment:creq-1" {
			t.Fatalf("Idempotency-Key = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"ok":true}}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "sk-admin", 5*time.Second)
	err := client.SubtractBalance(context.Background(), 42, 1.25, "note", "punishment:creq-1")
	if err != nil {
		t.Fatalf("SubtractBalance returned error: %v", err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/sub2api -run 'TestClientListUpstreamErrors|TestClientSubtractBalanceSendsIdempotencyKey' -v
```

Expected: FAIL because the `internal/sub2api` package does not exist yet.

- [ ] **Step 3: Write minimal implementation**

`internal/sub2api/client.go`

```go
package sub2api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Query struct {
	StartTime time.Time
	EndTime   time.Time
	Page      int
	PageSize  int
	Q         string
	View      string
	RequestID string
	ClientRequestID string
}

type UpstreamError struct {
	ID              int64  `json:"id"`
	Message         string `json:"message"`
	RequestID       string `json:"request_id"`
	ClientRequestID string `json:"client_request_id"`
	UserID          *int64 `json:"user_id"`
}

type UpstreamErrorDetail struct {
	UpstreamError
	UpstreamErrorMessage string `json:"upstream_error_message"`
	UpstreamErrorDetail  string `json:"upstream_error_detail"`
	UpstreamErrors       string `json:"upstream_errors"`
}

type SystemLog struct {
	ID              int64  `json:"id"`
	Message         string `json:"message"`
	RequestID       string `json:"request_id"`
	ClientRequestID string `json:"client_request_id"`
}

type paginatedEnvelope[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Items []T `json:"items"`
	} `json:"data"`
}

type detailEnvelope[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func NewClient(baseURL, apiKey string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		http:    &http.Client{Timeout: timeout},
	}
}

func (c *Client) ListUpstreamErrors(ctx context.Context, query Query) ([]UpstreamError, error) {
	var out paginatedEnvelope[UpstreamError]
	if err := c.get(ctx, "/api/v1/admin/ops/upstream-errors", query.values(), &out); err != nil {
		return nil, err
	}
	return out.Data.Items, nil
}

func (c *Client) GetUpstreamError(ctx context.Context, id int64) (UpstreamErrorDetail, error) {
	var out detailEnvelope[UpstreamErrorDetail]
	err := c.get(ctx, fmt.Sprintf("/api/v1/admin/ops/upstream-errors/%d", id), nil, &out)
	return out.Data, err
}

func (c *Client) ListSystemLogs(ctx context.Context, query Query) ([]SystemLog, error) {
	var out paginatedEnvelope[SystemLog]
	if err := c.get(ctx, "/api/v1/admin/ops/system-logs", query.values(), &out); err != nil {
		return nil, err
	}
	return out.Data.Items, nil
}

func (c *Client) SubtractBalance(ctx context.Context, userID int64, amount float64, note, idemKey string) error {
	body, err := json.Marshal(map[string]any{
		"balance":   amount,
		"operation": "subtract",
		"notes":     note,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+fmt.Sprintf("/api/v1/admin/users/%d/balance", userID), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("Idempotency-Key", idemKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("balance API returned status %d", resp.StatusCode)
	}
	return nil
}

func (q Query) values() url.Values {
	values := url.Values{}
	if !q.StartTime.IsZero() {
		values.Set("start_time", q.StartTime.Format(time.RFC3339))
	}
	if !q.EndTime.IsZero() {
		values.Set("end_time", q.EndTime.Format(time.RFC3339))
	}
	if q.Page > 0 {
		values.Set("page", strconv.Itoa(q.Page))
	}
	if q.PageSize > 0 {
		values.Set("page_size", strconv.Itoa(q.PageSize))
	}
	if strings.TrimSpace(q.Q) != "" {
		values.Set("q", q.Q)
	}
	if strings.TrimSpace(q.View) != "" {
		values.Set("view", q.View)
	}
	if strings.TrimSpace(q.RequestID) != "" {
		values.Set("request_id", q.RequestID)
	}
	if strings.TrimSpace(q.ClientRequestID) != "" {
		values.Set("client_request_id", q.ClientRequestID)
	}
	return values
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	endpoint := c.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GET %s returned status %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/sub2api -run 'TestClientListUpstreamErrors|TestClientSubtractBalanceSendsIdempotencyKey' -v
go test ./...
```

Expected:

- list request uses `/api/v1/admin/ops/upstream-errors`
- balance request includes `x-api-key` and deterministic `Idempotency-Key`
- response envelope decoding succeeds

- [ ] **Step 5: Commit**

```bash
git add internal/sub2api/client.go internal/sub2api/client_test.go
git commit -m "feat: add sub2api admin api client"
```

## Task 5: Implement The Processing Engine

**Files:**
- Create: `internal/app/types.go`
- Create: `internal/app/run.go`
- Test: `internal/app/run_test.go`

- [ ] **Step 1: Write the failing orchestration tests**

```go
package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

func TestRunOncePenalizesConfirmedViolation(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy_violation"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorMessage: "content_policy_violation"},
		},
	}
	store := newMemoryStore()
	runner := Runner{
		Config: Config{
			PollInterval:    5 * time.Second,
			LookbackWindow:  2 * time.Minute,
			PageSize:        100,
			PenaltyEnabled:  true,
			PenaltyAmount:   1.25,
			MatchCodes:      []string{"content_policy_violation", "auto_suspected_policy_violation"},
			DryRun:          false,
		},
		Client: client,
		Store:  store,
		Now:    func() time.Time { return time.Unix(120, 0).UTC() },
	}

	summary, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if summary.Penalized != 1 {
		t.Fatalf("Penalized = %d, want 1", summary.Penalized)
	}
	if client.subtractCalls != 1 {
		t.Fatalf("subtractCalls = %d, want 1", client.subtractCalls)
	}
}

func TestRunOnceSkipsDuplicatePenaltyKey(t *testing.T) {
	store := newMemoryStore()
	_ = store.UpsertDetected(context.Background(), state.Record{
		PenaltyKey: "creq-1",
		Status:     state.StatusPenalized,
	})
	runner := Runner{
		Config: Config{
			PollInterval:    5 * time.Second,
			LookbackWindow:  2 * time.Minute,
			PageSize:        100,
			PenaltyEnabled:  true,
			PenaltyAmount:   1.25,
			MatchCodes:      []string{"content_policy_violation"},
			DryRun:          false,
		},
		Client: &stubClient{
			listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy_violation"}},
			details: map[int64]sub2api.UpstreamErrorDetail{
				9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorMessage: "content_policy_violation"},
			},
		},
		Store: store,
		Now:   func() time.Time { return time.Unix(120, 0).UTC() },
	}

	summary, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if summary.SkippedDuplicate != 1 {
		t.Fatalf("SkippedDuplicate = %d, want 1", summary.SkippedDuplicate)
	}
}

func TestRunOnceStoresFallbackEvidenceWithoutPunishing(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy_violation"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorDetail: "policy review pending"},
		},
		logs: []sub2api.SystemLog{{ID: 11, ClientRequestID: "creq-1", Message: "policy_violation trace"}},
	}
	store := newMemoryStore()
	runner := Runner{
		Config: Config{
			PollInterval:    5 * time.Second,
			LookbackWindow:  2 * time.Minute,
			PageSize:        100,
			PenaltyEnabled:  true,
			PenaltyAmount:   1.25,
			MatchCodes:      []string{"content_policy_violation"},
			DryRun:          false,
		},
		Client: client,
		Store:  store,
		Now:    func() time.Time { return time.Unix(120, 0).UTC() },
	}

	summary, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if summary.Ignored != 1 {
		t.Fatalf("Ignored = %d, want 1", summary.Ignored)
	}
	if client.subtractCalls != 0 {
		t.Fatalf("subtractCalls = %d, want 0", client.subtractCalls)
	}
}

func int64Ptr(v int64) *int64 { return &v }

type memoryStore struct {
	records map[string]state.Record
}

func newMemoryStore() *memoryStore {
	return &memoryStore{records: map[string]state.Record{}}
}

func (m *memoryStore) UpsertDetected(_ context.Context, record state.Record) error {
	m.records[record.PenaltyKey] = record
	return nil
}

func (m *memoryStore) GetByPenaltyKey(_ context.Context, key string) (state.Record, bool, error) {
	record, ok := m.records[key]
	return record, ok, nil
}

func (m *memoryStore) MarkPenalized(_ context.Context, key string) error {
	record := m.records[key]
	record.Status = state.StatusPenalized
	m.records[key] = record
	return nil
}

func (m *memoryStore) MarkFailed(_ context.Context, key, status, lastError string) error {
	record := m.records[key]
	record.Status = status
	record.LastError = lastError
	m.records[key] = record
	return nil
}

func (m *memoryStore) ListFailed(_ context.Context) ([]state.Record, error) {
	var out []state.Record
	for _, record := range m.records {
		if record.Status == state.StatusFailedRetryable || record.Status == state.StatusFailedPermanent {
			out = append(out, record)
		}
	}
	return out, nil
}

type stubClient struct {
	listItems      []sub2api.UpstreamError
	details        map[int64]sub2api.UpstreamErrorDetail
	logs           []sub2api.SystemLog
	subtractCalls  int
	subtractErr    error
}

func (s *stubClient) ListUpstreamErrors(context.Context, sub2api.Query) ([]sub2api.UpstreamError, error) {
	return s.listItems, nil
}

func (s *stubClient) GetUpstreamError(_ context.Context, id int64) (sub2api.UpstreamErrorDetail, error) {
	item, ok := s.details[id]
	if !ok {
		return sub2api.UpstreamErrorDetail{}, errors.New("missing detail")
	}
	return item, nil
}

func (s *stubClient) ListSystemLogs(context.Context, sub2api.Query) ([]sub2api.SystemLog, error) {
	return s.logs, nil
}

func (s *stubClient) SubtractBalance(context.Context, int64, float64, string, string) error {
	s.subtractCalls++
	return s.subtractErr
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/app -run 'TestRunOnce' -v
```

Expected: FAIL because the runner, app types, and memory-store testing harness do not exist yet.

- [ ] **Step 3: Write minimal implementation**

`internal/app/types.go`

```go
package app

import (
	"context"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type Config struct {
	PollInterval    time.Duration
	LookbackWindow  time.Duration
	PageSize        int
	PenaltyEnabled  bool
	PenaltyAmount   float64
	MatchCodes      []string
	DryRun          bool
}

type Client interface {
	ListUpstreamErrors(context.Context, sub2api.Query) ([]sub2api.UpstreamError, error)
	GetUpstreamError(context.Context, int64) (sub2api.UpstreamErrorDetail, error)
	ListSystemLogs(context.Context, sub2api.Query) ([]sub2api.SystemLog, error)
	SubtractBalance(context.Context, int64, float64, string, string) error
}

type Store interface {
	UpsertDetected(context.Context, state.Record) error
	GetByPenaltyKey(context.Context, string) (state.Record, bool, error)
	MarkPenalized(context.Context, string) error
	MarkFailed(context.Context, string, string, string) error
	ListFailed(context.Context) ([]state.Record, error)
}

type Summary struct {
	Scanned          int
	Penalized        int
	SkippedDuplicate int
	Ignored          int
	Retryable        int
}
```

`internal/app/run.go`

```go
package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"sub2api-punishment/internal/policy"
	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type Runner struct {
	Config Config
	Client Client
	Store  Store
	Now    func() time.Time
}

func (r Runner) RunOnce(ctx context.Context) (Summary, error) {
	now := time.Now().UTC()
	if r.Now != nil {
		now = r.Now().UTC()
	}
	start := now.Add(-r.Config.LookbackWindow)

	var summary Summary
	for page := 1; ; page++ {
		items, err := r.Client.ListUpstreamErrors(ctx, sub2api.Query{
			StartTime: start,
			EndTime:   now,
			Page:      page,
			PageSize:  r.Config.PageSize,
			Q:         "policy_violation",
			View:      "all",
		})
		if err != nil {
			return Summary{}, err
		}
		if len(items) == 0 {
			break
		}
		summary.Scanned += len(items)

		for _, item := range items {
			detail, err := r.Client.GetUpstreamError(ctx, item.ID)
			if err != nil {
				return summary, err
			}

			code, ok := policy.Classify(policy.Detail{
				UpstreamErrorMessage: detail.UpstreamErrorMessage,
				UpstreamErrorDetail:  detail.UpstreamErrorDetail,
				UpstreamErrors:       detail.UpstreamErrors,
				Message:              detail.Message,
			}, r.Config.MatchCodes)

			userID := userIDValue(detail.UserID)
			if userID <= 0 {
				_ = r.Store.UpsertDetected(ctx, state.Record{
					PenaltyKey:    fmt.Sprintf("skip:%d", item.ID),
					OpsErrorID:    detail.ID,
					RequestID:     detail.RequestID,
					Status:        state.StatusSkippedMissingID,
					PenaltyAmount: r.Config.PenaltyAmount,
				})
				summary.Ignored++
				continue
			}

			penaltyKey, keyOK := policy.BuildPenaltyKey(detail.ClientRequestID, userID, detail.RequestID)
			if !keyOK {
				_ = r.Store.UpsertDetected(ctx, state.Record{
					PenaltyKey:    fmt.Sprintf("skip:%d", item.ID),
					UserID:        userID,
					OpsErrorID:    detail.ID,
					RequestID:     detail.RequestID,
					Status:        state.StatusSkippedMissingID,
					PenaltyAmount: r.Config.PenaltyAmount,
				})
				summary.Ignored++
				continue
			}

			existing, exists, err := r.Store.GetByPenaltyKey(ctx, penaltyKey)
			if err != nil {
				return summary, err
			}
			if exists && existing.Status == state.StatusPenalized {
				summary.SkippedDuplicate++
				continue
			}

			notes := ""
			if ok {
				notes = policy.BuildPenaltyNote(code, detail.ClientRequestID, detail.RequestID, detail.ID)
			} else {
				logs, logErr := r.Client.ListSystemLogs(ctx, sub2api.Query{
					StartTime:       start,
					EndTime:         now,
					Page:            1,
					PageSize:        20,
					Q:               "policy_violation",
					RequestID:       detail.RequestID,
					ClientRequestID: detail.ClientRequestID,
				})
				if logErr == nil && len(logs) > 0 {
					notes = logs[0].Message
				}
				_ = r.Store.UpsertDetected(ctx, state.Record{
					PenaltyKey:      penaltyKey,
					UserID:          userID,
					OpsErrorID:      detail.ID,
					ClientRequestID: detail.ClientRequestID,
					RequestID:       detail.RequestID,
					PenaltyAmount:   r.Config.PenaltyAmount,
					Status:          state.StatusIgnoredNoExactHit,
					IdempotencyKey:  policy.BuildIdempotencyKey(penaltyKey),
					Notes:           notes,
				})
				summary.Ignored++
				continue
			}

			record := state.Record{
				PenaltyKey:      penaltyKey,
				UserID:          userID,
				OpsErrorID:      detail.ID,
				ClientRequestID: detail.ClientRequestID,
				RequestID:       detail.RequestID,
				ViolationCode:   code,
				PenaltyAmount:   r.Config.PenaltyAmount,
				Status:          state.StatusDetected,
				IdempotencyKey:  policy.BuildIdempotencyKey(penaltyKey),
				Notes:           notes,
			}
			if err := r.Store.UpsertDetected(ctx, record); err != nil {
				return summary, err
			}

			if r.Config.DryRun || !r.Config.PenaltyEnabled {
				summary.Ignored++
				continue
			}

			if err := r.Client.SubtractBalance(ctx, userID, r.Config.PenaltyAmount, notes, record.IdempotencyKey); err != nil {
				status := state.StatusFailedRetryable
				if strings.Contains(strings.ToLower(err.Error()), "status 4") {
					status = state.StatusFailedPermanent
				} else {
					summary.Retryable++
				}
				_ = r.Store.MarkFailed(ctx, penaltyKey, status, err.Error())
				continue
			}

			if err := r.Store.MarkPenalized(ctx, penaltyKey); err != nil {
				return summary, err
			}
			summary.Penalized++
		}

		if len(items) < r.Config.PageSize {
			break
		}
	}

	return summary, nil
}

func userIDValue(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/app -run 'TestRunOnce' -v
go test ./...
```

Expected:

- confirmed violations call `SubtractBalance` exactly once
- already-penalized keys are skipped
- non-exact hits collect fallback evidence from `system-logs` and do not punish

- [ ] **Step 5: Commit**

```bash
git add internal/app/types.go internal/app/run.go internal/app/run_test.go
git commit -m "feat: add punishment processing engine"
```

## Task 6: Wire CLI Modes And Operational Docs

**Files:**
- Modify: `cmd/sub2api-punishment/main.go`
- Modify: `internal/app/run.go`
- Create: `README.md`

- [ ] **Step 1: Write the failing runner-mode tests**

```go
package app

import (
	"context"
	"testing"
	"time"

	"sub2api-punishment/internal/state"
)

func TestReplayUsesExplicitWindow(t *testing.T) {
	store := newMemoryStore()
	runner := Runner{
		Config: Config{
			PollInterval:   5 * time.Second,
			LookbackWindow: 2 * time.Minute,
			PageSize:       100,
			MatchCodes:     []string{"content_policy_violation"},
			DryRun:         true,
		},
		Client: &stubClient{},
		Store:  store,
		Now:    func() time.Time { return time.Unix(600, 0).UTC() },
	}

	if _, err := runner.Replay(context.Background(), 30*time.Minute); err != nil {
		t.Fatalf("Replay returned error: %v", err)
	}
}

func TestListFailedReturnsStoreRows(t *testing.T) {
	store := newMemoryStore()
	_ = store.UpsertDetected(context.Background(), state.Record{
		PenaltyKey: "creq-1",
		Status:     state.StatusDetected,
	})
	_ = store.MarkFailed(context.Background(), "creq-1", state.StatusFailedRetryable, "timeout")

	runner := Runner{Store: store}
	items, err := runner.ListFailed(context.Background())
	if err != nil {
		t.Fatalf("ListFailed returned error: %v", err)
	}
	if len(items) != 1 || items[0].PenaltyKey != "creq-1" {
		t.Fatalf("ListFailed = %+v", items)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:

```bash
go test ./internal/app -run 'TestReplayUsesExplicitWindow|TestListFailedReturnsStoreRows' -v
```

Expected: FAIL because `Replay` and `ListFailed` do not exist yet.

- [ ] **Step 3: Write minimal implementation**

Append to `internal/app/run.go`

```go
func (r Runner) Replay(ctx context.Context, window time.Duration) (Summary, error) {
	clone := r
	clone.Config.LookbackWindow = window
	return clone.RunOnce(ctx)
}

func (r Runner) ListFailed(ctx context.Context) ([]state.Record, error) {
	return r.Store.ListFailed(ctx)
}

func (r Runner) Daemon(ctx context.Context) error {
	ticker := time.NewTicker(r.Config.PollInterval)
	defer ticker.Stop()

	if _, err := r.RunOnce(ctx); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if _, err := r.RunOnce(ctx); err != nil {
				return err
			}
		}
	}
}
```

Replace `cmd/sub2api-punishment/main.go`

```go
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"sub2api-punishment/internal/app"
	"sub2api-punishment/internal/config"
	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

func main() {
	cfg, err := config.LoadFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	store, err := state.Open(cfg.SQLitePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	runner := app.Runner{
		Config: app.Config{
			PollInterval:    cfg.PollInterval,
			LookbackWindow:  cfg.LookbackWindow,
			PageSize:        cfg.PageSize,
			PenaltyEnabled:  cfg.PenaltyEnabled,
			PenaltyAmount:   cfg.PenaltyAmount,
			MatchCodes:      cfg.MatchCodes,
			DryRun:          cfg.DryRun,
		},
		Client: sub2api.NewClient(cfg.BaseURL, cfg.AdminAPIKey, cfg.HTTPTimeout),
		Store:  store,
	}

	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sub2api-punishment <daemon|once|replay|list-failed> [minutes]")
		os.Exit(2)
	}

	ctx := context.Background()
	switch os.Args[1] {
	case "daemon":
		err = runner.Daemon(ctx)
	case "once":
		var summary app.Summary
		summary, err = runner.RunOnce(ctx)
		if err == nil {
			fmt.Printf("scanned=%d penalized=%d ignored=%d retryable=%d\n", summary.Scanned, summary.Penalized, summary.Ignored, summary.Retryable)
		}
	case "replay":
		window := 30 * time.Minute
		if len(os.Args) > 2 {
			minutes, parseErr := strconv.Atoi(os.Args[2])
			if parseErr != nil || minutes <= 0 {
				fmt.Fprintln(os.Stderr, "replay minutes must be > 0")
				os.Exit(2)
			}
			window = time.Duration(minutes) * time.Minute
		}
		var summary app.Summary
		summary, err = runner.Replay(ctx, window)
		if err == nil {
			fmt.Printf("replay penalized=%d ignored=%d\n", summary.Penalized, summary.Ignored)
		}
	case "list-failed":
		var rows []state.Record
		rows, err = runner.ListFailed(ctx)
		if err == nil {
			for _, row := range rows {
				fmt.Printf("%s %s %s\n", row.PenaltyKey, row.Status, row.LastError)
			}
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: sub2api-punishment <daemon|once|replay|list-failed> [minutes]")
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
```

`README.md`

```md
# sub2api-punishment

Standalone sidecar for fixed-amount punishment of explicit upstream image policy violations in Sub2API.

## Commands

- `go run ./cmd/sub2api-punishment once`
- `go run ./cmd/sub2api-punishment daemon`
- `go run ./cmd/sub2api-punishment replay 30`
- `go run ./cmd/sub2api-punishment list-failed`

## Required Environment Variables

- `SUB2API_BASE_URL`
- `SUB2API_ADMIN_API_KEY`

## Safe Rollout

Start with `DRY_RUN=true` and verify local SQLite records before enabling live balance deductions.
```

- [ ] **Step 4: Run test to verify it passes**

Run:

```bash
go test ./internal/app -run 'TestReplayUsesExplicitWindow|TestListFailedReturnsStoreRows' -v
go test ./...
```

Expected:

- replay delegates to the same processing flow with an explicit window
- failed rows are surfaced from SQLite-backed state
- the CLI compiles with all four subcommands wired

- [ ] **Step 5: Commit**

```bash
git add cmd/sub2api-punishment/main.go internal/app/run.go README.md
git commit -m "feat: add runner modes and operator docs"
```
