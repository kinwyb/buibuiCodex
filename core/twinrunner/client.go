package twinrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenRequest 是 runner 打开用户页面的请求。
type OpenRequest struct {
	UserID string `json:"userID"`
	Token  string `json:"token"`
	Mode   string `json:"mode"`
}

// CloseRequest 是 runner 关闭单个用户页面的请求。
type CloseRequest struct {
	UserID string `json:"userID"`
	Reason string `json:"reason"`
}

// ActiveRequest 是通知 runner 用户任务开始/结束的请求。
type ActiveRequest struct {
	UserID string `json:"userID"`
	Active bool   `json:"active"`
}

// CloseAllRequest 是 runner 关闭全部页面的请求。
type CloseAllRequest struct {
	Reason string `json:"reason"`
}

// SessionInfo 是 runner 返回的会话摘要。
type SessionInfo struct {
	UserID       string    `json:"userID"`
	ViewerID     string    `json:"viewerID"`
	State        string    `json:"state"`
	OpenedAt     time.Time `json:"openedAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	Busy         bool      `json:"busy"`
}

type sessionsResponse struct {
	Sessions []SessionInfo `json:"sessions"`
	Count    int           `json:"count"`
	MaxPages int           `json:"maxPages"`
}

// Health 是 runner 健康检查响应。
type Health struct {
	OK               bool `json:"ok"`
	BrowserConnected bool `json:"browserConnected"`
	Sessions         int  `json:"sessions"`
	MaxPages         int  `json:"maxPages"`
}

// Client 调用 twin-runner 的控制接口。
type Client struct {
	baseURL string
	secret  string
	http    *http.Client
}

// NewClient 创建 twin-runner HTTP 客户端。
func NewClient(baseURL, secret string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		secret:  secret,
		http:    &http.Client{Timeout: timeout},
	}
}

// Open 请求 runner 为用户打开页面。
func (c *Client) Open(ctx context.Context, req OpenRequest) error {
	var out okResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/open", req, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("%w: response ok=false", ErrRunnerUnavailable)
	}
	return nil
}

// Close 请求 runner 关闭用户页面。
func (c *Client) Close(ctx context.Context, userID, reason string) error {
	var out okResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/close", CloseRequest{UserID: userID, Reason: reason}, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("%w: response ok=false", ErrRunnerUnavailable)
	}
	return nil
}

// SetActive 通知 runner 用户是否有进行中的数字分身任务，空闲回收由 runner 维护。
func (c *Client) SetActive(ctx context.Context, userID string, active bool) error {
	var out okResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/active", ActiveRequest{UserID: userID, Active: active}, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("%w: response ok=false", ErrRunnerUnavailable)
	}
	return nil
}

// CloseAll 请求 runner 关闭全部页面。
func (c *Client) CloseAll(ctx context.Context, reason string) error {
	var out okResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/close-all", CloseAllRequest{Reason: reason}, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("%w: response ok=false", ErrRunnerUnavailable)
	}
	return nil
}

// Health 查询 runner 健康状态。
func (c *Client) Health(ctx context.Context) (Health, error) {
	var out Health
	if err := c.doJSON(ctx, http.MethodGet, "/v1/health", nil, &out); err != nil {
		return Health{}, err
	}
	return out, nil
}

// Sessions 查询 runner 当前打开的页面会话。
func (c *Client) Sessions(ctx context.Context) ([]SessionInfo, error) {
	var out sessionsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions", nil, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

type okResponse struct {
	OK bool `json:"ok"`
}

type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("%w: marshal request: %w", ErrRunnerUnavailable, err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return fmt.Errorf("%w: build request: %w", ErrRunnerUnavailable, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: read response: %w", ErrRunnerUnavailable, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return statusError(resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: decode response: %w", ErrRunnerUnavailable, err)
	}
	return nil
}

func statusError(status int, raw []byte) error {
	var body errorResponse
	_ = json.Unmarshal(raw, &body)
	detail := fmt.Sprintf("status=%d", status)
	if body.Error != "" {
		detail += " error=" + body.Error
	}
	if body.Message != "" {
		detail += " message=" + body.Message
	}
	switch status {
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: %s", ErrRunnerCapacityExhausted, detail)
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrRunnerOpenFailed, detail)
	default:
		return fmt.Errorf("%w: %s", ErrRunnerUnavailable, detail)
	}
}
