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
	"sync"
	"time"
)

type Query struct {
	StartTime       time.Time
	EndTime         time.Time
	Page            int
	PageSize        int
	Q               string
	View            string
	RequestID       string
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

type User struct {
	ID       int64  `json:"id"`
	Email    string `json:"email"`
	Username string `json:"username"`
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

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	} `json:"data"`
}

type Client struct {
	baseURL       string
	adminEmail    string
	adminPassword string
	http          *http.Client

	mu        sync.RWMutex
	tokenType string
	token     string
}

func NewClient(baseURL, adminEmail, adminPassword string, timeout time.Duration) (*Client, error) {
	client := &Client{
		baseURL:       strings.TrimRight(baseURL, "/"),
		adminEmail:    strings.TrimSpace(adminEmail),
		adminPassword: strings.TrimSpace(adminPassword),
		http:          &http.Client{Timeout: timeout},
	}
	if err := client.Login(context.Background()); err != nil {
		return nil, err
	}
	return client, nil
}

func (c *Client) Login(ctx context.Context) error {
	body, err := json.Marshal(loginRequest{
		Email:    c.adminEmail,
		Password: c.adminPassword,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("login returned status %d", resp.StatusCode)
	}

	var out loginEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return err
	}
	if strings.TrimSpace(out.Data.AccessToken) == "" {
		return fmt.Errorf("login response missing access_token")
	}

	tokenType := strings.TrimSpace(out.Data.TokenType)
	if tokenType == "" {
		tokenType = "Bearer"
	}

	c.mu.Lock()
	c.tokenType = tokenType
	c.token = strings.TrimSpace(out.Data.AccessToken)
	c.mu.Unlock()
	return nil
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

func (c *Client) GetUser(ctx context.Context, id int64) (User, error) {
	var out detailEnvelope[User]
	err := c.get(ctx, fmt.Sprintf("/api/v1/admin/users/%d", id), nil, &out)
	return out.Data, err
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
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", c.authorizationHeader())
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
	req.Header.Set("Authorization", c.authorizationHeader())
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

func (c *Client) authorizationHeader() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return strings.TrimSpace(c.tokenType) + " " + strings.TrimSpace(c.token)
}
