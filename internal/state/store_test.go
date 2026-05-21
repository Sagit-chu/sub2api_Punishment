package state

import (
	"context"
	"testing"
	"time"
)

func TestStoreUpsertDetectedAndLookup(t *testing.T) {
	store, err := Open("file:test-store-1?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	record := Record{
		PenaltyKey:      "creq-1",
		UserID:          42,
		OpsErrorID:      99,
		ClientRequestID: "creq-1",
		RequestID:       "req-1",
		ViolationCode:   "content_policy_violation",
		PenaltyAmount:   1.25,
		Status:          StatusDetected,
		IdempotencyKey:  "punishment:creq-1",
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

func TestStoreAlertLifecycleAndLookup(t *testing.T) {
	store, err := Open("file:test-alert-store-1?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	record := AlertRecord{
		UserID:       42,
		Threshold:    5,
		PenaltyCount: 5,
		Email:        "user@example.com",
		Status:       AlertStatusPending,
	}
	if err := store.UpsertAlert(context.Background(), record); err != nil {
		t.Fatalf("UpsertAlert returned error: %v", err)
	}

	got, ok, err := store.GetAlert(context.Background(), 42, 5)
	if err != nil || !ok {
		t.Fatalf("GetAlert = (%v, %t, %v), want hit", got, ok, err)
	}
	if got.Email != "user@example.com" || got.Status != AlertStatusPending {
		t.Fatalf("GetAlert = %+v, want inserted values", got)
	}

	record.PenaltyCount = 6
	record.Email = "new@example.com"
	record.Status = AlertStatusSent
	if err := store.UpsertAlert(context.Background(), record); err != nil {
		t.Fatalf("UpsertAlert update returned error: %v", err)
	}

	got, ok, err = store.GetAlert(context.Background(), 42, 5)
	if err != nil || !ok {
		t.Fatalf("GetAlert after update = (%v, %t, %v), want hit", got, ok, err)
	}
	if got.PenaltyCount != 6 || got.Email != "new@example.com" || got.Status != AlertStatusSent {
		t.Fatalf("GetAlert after update = %+v, want updated values", got)
	}
}

func TestStoreCountPenalizedByUserSince(t *testing.T) {
	store, err := Open("file:test-alert-store-2?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	for _, record := range []Record{
		{PenaltyKey: "a", UserID: 7, Status: StatusDetected},
		{PenaltyKey: "b", UserID: 7, Status: StatusDetected},
		{PenaltyKey: "c", UserID: 8, Status: StatusDetected},
	} {
		if err := store.UpsertDetected(context.Background(), record); err != nil {
			t.Fatalf("UpsertDetected returned error: %v", err)
		}
	}

	if err := store.MarkPenalized(context.Background(), "a"); err != nil {
		t.Fatalf("MarkPenalized returned error: %v", err)
	}
	if err := store.MarkPenalized(context.Background(), "b"); err != nil {
		t.Fatalf("MarkPenalized returned error: %v", err)
	}
	if err := store.MarkPenalized(context.Background(), "c"); err != nil {
		t.Fatalf("MarkPenalized returned error: %v", err)
	}

	if _, err := store.db.Exec(`UPDATE audit_records SET updated_at = '2000-01-01T00:00:00Z' WHERE penalty_key = 'a'`); err != nil {
		t.Fatalf("update audit timestamp: %v", err)
	}

	count, err := store.CountPenalizedByUserSince(context.Background(), 7, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("CountPenalizedByUserSince returned error: %v", err)
	}
	if count != 1 {
		t.Fatalf("CountPenalizedByUserSince = %d, want 1", count)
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
