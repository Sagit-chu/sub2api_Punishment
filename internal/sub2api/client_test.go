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
