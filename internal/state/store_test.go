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
