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
