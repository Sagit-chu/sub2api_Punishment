package app

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"sub2api-punishment/internal/alert"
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
			PollInterval:   5 * time.Second,
			LookbackWindow: 2 * time.Minute,
			PageSize:       100,
			PenaltyEnabled: true,
			PenaltyAmount:  1.25,
			MatchCodes:     []string{"content_policy_violation", "auto_suspected_policy_violation"},
			DryRun:         false,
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
			PollInterval:   5 * time.Second,
			LookbackWindow: 2 * time.Minute,
			PageSize:       100,
			PenaltyEnabled: true,
			PenaltyAmount:  1.25,
			MatchCodes:     []string{"content_policy_violation"},
			DryRun:         false,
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
			PollInterval:   5 * time.Second,
			LookbackWindow: 2 * time.Minute,
			PageSize:       100,
			PenaltyEnabled: true,
			PenaltyAmount:  1.25,
			MatchCodes:     []string{"content_policy_violation"},
			DryRun:         false,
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

func TestRunOnceDoesNotPrefilterOutSecurityPolicyMessages(t *testing.T) {
	client := &stubClient{
		requireEmptyListQuery: true,
		listItems: []sub2api.UpstreamError{{
			ID:              58580,
			UserID:          int64Ptr(1),
			ClientRequestID: "f489f1fa-f27a-47c6-bcd5-f8abf2c8ee6d",
			RequestID:       "01ca99b7-fd0e-4b42-82fe-0885b465e723",
			Message:         "Denied by Security Policy: A 10x credit penalty has been incurred for this request.",
		}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			58580: {
				UpstreamError:        sub2api.UpstreamError{ID: 58580, UserID: int64Ptr(1), ClientRequestID: "f489f1fa-f27a-47c6-bcd5-f8abf2c8ee6d", RequestID: "01ca99b7-fd0e-4b42-82fe-0885b465e723"},
				UpstreamErrorMessage: "图片疑似违规，已自动隐藏并按违规处理；管理员复核后如误判可恢复",
				UpstreamErrorDetail:  `{"error":{"code":"auto_suspected_policy_violation","message":"图片疑似违规，已自动隐藏并按违规处理；管理员复核后如误判可恢复","type":"invalid_request_error"}}`,
			},
		},
	}
	store := newMemoryStore()
	runner := Runner{
		Config: Config{
			PollInterval:   5 * time.Second,
			LookbackWindow: 5 * time.Minute,
			PageSize:       100,
			PenaltyEnabled: true,
			PenaltyAmount:  10,
			MatchCodes:     []string{"content_policy_violation", "auto_suspected_policy_violation"},
			DryRun:         true,
		},
		Client: client,
		Store:  store,
		Now:    func() time.Time { return time.Unix(600, 0).UTC() },
	}

	summary, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if summary.Scanned != 1 {
		t.Fatalf("Scanned = %d, want 1", summary.Scanned)
	}
	if _, ok := store.records["f489f1fa-f27a-47c6-bcd5-f8abf2c8ee6d"]; !ok {
		t.Fatal("expected detected record for security policy message")
	}
}

func TestRunOnceLogsPenalizedEventDetails(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorDetail: `{"error":{"code":"content_policy_violation"}}`},
		},
	}
	store := newMemoryStore()
	var buf sinkBuffer
	runner := Runner{
		Config: Config{
			PollInterval:   5 * time.Second,
			LookbackWindow: 2 * time.Minute,
			PageSize:       100,
			PenaltyEnabled: true,
			PenaltyAmount:  0.3,
			MatchCodes:     []string{"content_policy_violation", "auto_suspected_policy_violation"},
			DryRun:         false,
		},
		Client: client,
		Store:  store,
		Now:    func() time.Time { return time.Unix(120, 0).UTC() },
		Log:    io.Writer(&buf),
	}

	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	got := buf.String()
	if got == "" {
		t.Fatal("expected log output")
	}
	for _, want := range []string{
		"event=penalized",
		"user_id=42",
		"amount=0.30",
		"code=content_policy_violation",
		"client_request_id=creq-1",
	} {
		if !contains(got, want) {
			t.Fatalf("log output missing %q: %s", want, got)
		}
	}
}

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

func TestRunOncePrunesOldRecordsBeforeProcessing(t *testing.T) {
	store := newMemoryStore()
	store.records["old"] = state.Record{
		PenaltyKey: "old",
		Status:     state.StatusPenalized,
		UpdatedAt:  time.Unix(0, 0).UTC(),
	}
	runner := Runner{
		Config: Config{
			PollInterval:    5 * time.Second,
			LookbackWindow:  2 * time.Minute,
			PageSize:        100,
			RetentionWindow: 7 * 24 * time.Hour,
			MatchCodes:      []string{"content_policy_violation"},
			DryRun:          true,
		},
		Client: &stubClient{},
		Store:  store,
		Now:    func() time.Time { return time.Unix(8*24*3600, 0).UTC() },
	}

	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce returned error: %v", err)
	}
	if _, ok := store.records["old"]; ok {
		t.Fatal("expected old record to be pruned")
	}
}

func TestRunOnceSendsAlertOnlyAfterSuccessfulPenalty(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorMessage: `{"error":{"code":"content_policy_violation"}}`},
		},
	}
	alerts := &stubNotifier{}
	runner := Runner{
		Config: Config{
			PollInterval:         5 * time.Second,
			LookbackWindow:       2 * time.Minute,
			RetentionWindow:      7 * 24 * time.Hour,
			PageSize:             100,
			PenaltyEnabled:       true,
			PenaltyAmount:        0.3,
			PenaltyCurrency:      "USD",
			MatchCodes:           []string{"content_policy_violation"},
			DryRun:               false,
			AlertEnabled:         true,
			AlertThresholdLevels: []int{3, 5, 10},
		},
		Client:   client,
		Store:    newMemoryStore(),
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
	if alerts.last.Currency != "USD" {
		t.Fatalf("alert currency = %q, want USD", alerts.last.Currency)
	}
}

func TestRunOnceDoesNotFailWhenAlertSideEffectFails(t *testing.T) {
	client := &stubClient{
		listItems: []sub2api.UpstreamError{{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1", Message: "policy"}},
		details: map[int64]sub2api.UpstreamErrorDetail{
			9: {UpstreamError: sub2api.UpstreamError{ID: 9, UserID: int64Ptr(42), ClientRequestID: "creq-1", RequestID: "req-1"}, UpstreamErrorMessage: `{"error":{"code":"content_policy_violation"}}`},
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
			PenaltyCurrency:      "USD",
			MatchCodes:           []string{"content_policy_violation"},
			DryRun:               false,
			AlertEnabled:         true,
			AlertThresholdLevels: []int{3},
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

func (m *memoryStore) PruneOlderThan(_ context.Context, cutoff time.Time) error {
	for key, record := range m.records {
		if record.UpdatedAt.Before(cutoff) {
			delete(m.records, key)
		}
	}
	return nil
}

type stubClient struct {
	requireEmptyListQuery bool
	listItems             []sub2api.UpstreamError
	details               map[int64]sub2api.UpstreamErrorDetail
	logs                  []sub2api.SystemLog
	subtractCalls         int
	subtractErr           error
}

func (s *stubClient) ListUpstreamErrors(_ context.Context, query sub2api.Query) ([]sub2api.UpstreamError, error) {
	if s.requireEmptyListQuery && query.Q != "" {
		return nil, nil
	}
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

type sinkBuffer struct {
	data []byte
}

func (b *sinkBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *sinkBuffer) String() string {
	return string(b.data)
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && stringsContains(haystack, needle))
}

func stringsContains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
