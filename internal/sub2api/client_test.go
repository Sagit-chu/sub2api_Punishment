package sub2api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientListUpstreamErrorsAuthenticatesWithEmailAndPassword(t *testing.T) {
	var loginCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			loginCalls++
			if r.Method != http.MethodPost {
				t.Fatalf("login method = %s", r.Method)
			}
			var req struct {
				Email    string `json:"email"`
				Password string `json:"password"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode login body: %v", err)
			}
			if req.Email != "admin@example.com" || req.Password != "secret" {
				t.Fatalf("login body = %+v", req)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"access_token":"access-token","refresh_token":"refresh-token","token_type":"Bearer","expires_in":3600}}`))
		case "/api/v1/admin/ops/upstream-errors":
			if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
				t.Fatalf("Authorization = %q", got)
			}
			if got := r.Header.Get("x-api-key"); got != "" {
				t.Fatalf("x-api-key should not be sent, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"items":[{"id":7,"message":"policy_violation","client_request_id":"creq-1","request_id":"req-1","user_id":42}],"total":1,"page":1,"page_size":100,"pages":1}}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "admin@example.com", "secret", 5*time.Second)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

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
	if loginCalls != 1 {
		t.Fatalf("loginCalls = %d, want 1", loginCalls)
	}
	if len(items) != 1 || items[0].ClientRequestID != "creq-1" {
		t.Fatalf("ListUpstreamErrors decoded %+v", items)
	}
}

func TestClientSubtractBalanceSendsBearerAndIdempotencyKey(t *testing.T) {
	var loginCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			loginCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"access_token":"access-token","token_type":"Bearer"}}`))
		case "/api/v1/admin/users/42/balance":
			if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
				t.Fatalf("Authorization = %q", got)
			}
			if got := r.Header.Get("Idempotency-Key"); got != "punishment:creq-1" {
				t.Fatalf("Idempotency-Key = %q", got)
			}
			if got := r.Header.Get("x-api-key"); got != "" {
				t.Fatalf("x-api-key should not be sent, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"ok":true}}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "admin@example.com", "secret", 5*time.Second)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

	err = client.SubtractBalance(context.Background(), 42, 1.25, "note", "punishment:creq-1")
	if err != nil {
		t.Fatalf("SubtractBalance returned error: %v", err)
	}
	if loginCalls != 1 {
		t.Fatalf("loginCalls = %d, want 1", loginCalls)
	}
}

func TestClientGetUserReturnsPrimaryEmail(t *testing.T) {
	var loginCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			loginCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"access_token":"access-token","token_type":"Bearer"}}`))
		case "/api/v1/admin/users/42":
			if r.Method != http.MethodGet {
				t.Fatalf("method = %s", r.Method)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
				t.Fatalf("Authorization = %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"id":42,"email":"primary@example.com","username":"alice"}}`))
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
	if loginCalls != 1 {
		t.Fatalf("loginCalls = %d, want 1", loginCalls)
	}
	if user.ID != 42 || user.Email != "primary@example.com" || user.Username != "alice" {
		t.Fatalf("GetUser decoded %+v", user)
	}
}
