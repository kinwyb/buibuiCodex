// Package api 是本机 app 访问 buibuiCodex 服务端的 HTTP 客户端。
//
// 当前只包含登录接口：用账号密码换取后续访问 /ws/agent、/ws 用的 token 凭证
// （服务端开发期用 mcp/edp 按用户名签发）。服务端端点：POST <baseURL>/ws/login。
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultTimeout = 15 * time.Second
	loginPath      = "/ws/login"
	pageWSPath     = "/ws"
	agentWSPath    = "/ws/agent"
	agentFilesPath = "/ws/agent/files"
	maxErrorBytes  = 64 << 10
)

// Client 服务端 HTTP 客户端。BaseURL 形如 http://127.0.0.1:8765（不带 /ws）。
type Client struct {
	baseURL string
	http    *http.Client
}

// New 创建客户端；timeout <= 0 时用默认 15s。
func New(baseURL string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    &http.Client{Timeout: timeout},
	}
}

// LoginResult 登录成功后的服务端返回。
type LoginResult struct {
	Token     string `json:"token"`
	UserID    string `json:"userID"`
	ExpiresAt int64  `json:"expiresAt"`
}

// Login 用账号密码换取 token 凭证。
func (c *Client) Login(ctx context.Context, username, password string) (*LoginResult, error) {
	body, err := json.Marshal(map[string]string{
		"username": username,
		"password": password,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(loginPath), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造登录请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接服务端: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	var out LoginResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析登录响应失败: %w", err)
	}
	if out.Token == "" || out.UserID == "" {
		return nil, errors.New("登录响应缺少 token 或 userID")
	}
	return &out, nil
}

// apiError 把服务端 JSON 错误（{"code","message"}）翻译成 error。
func apiError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Message != "" {
		return errors.New(body.Message)
	}
	return fmt.Errorf("请求失败（HTTP %d）", resp.StatusCode)
}

// endpoint 拼接服务端地址与接口路径。
func (c *Client) endpoint(path string) string {
	return c.baseURL + path
}

// AgentWSURL 返回本机 agent 反向连接的 WebSocket 地址（/ws/agent?token=...）。
// http -> ws，https -> wss；服务端路径前缀（如有）会一并保留。
func (c *Client) AgentWSURL(token string) (string, error) {
	return c.wsURL(agentWSPath, token)
}

// PageWSURL 返回数字分身页面连接的 Agent WebSocket 地址（/ws，不带 token）。
// 页面用注入到 localStorage 的登录 token 自行鉴权，这里只提供地址。
func (c *Client) PageWSURL() (string, error) {
	return c.wsURL(pageWSPath, "")
}

func (c *Client) wsURL(path, token string) (string, error) {
	parsed, err := url.Parse(c.baseURL)
	if err != nil || parsed.Host == "" {
		return "", errors.New("服务端地址无效")
	}
	switch parsed.Scheme {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	default:
		return "", errors.New("服务端地址需为 http(s)")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + path
	if token != "" {
		query := parsed.Query()
		query.Set("token", token)
		parsed.RawQuery = query.Encode()
	}
	return parsed.String(), nil
}

// UploadedFile 上传到服务端 filestore 的文件信息（与 /ws/agent/files 响应一致）。
type UploadedFile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Mime      string `json:"mime,omitempty"`
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

// UploadFile 把本机文件上传到服务端，返回服务端文件信息（fileID 与下载地址）。
func (c *Client) UploadFile(ctx context.Context, token, name string, r io.Reader) (*UploadedFile, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()
	go func() {
		part, err := mw.CreateFormFile("file", name)
		if err == nil {
			_, err = io.Copy(part, r)
		}
		if err == nil {
			err = mw.Close()
		}
		_ = pw.CloseWithError(err)
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(agentFilesPath), pr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("上传文件失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	var out struct {
		Items []UploadedFile `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析上传响应失败: %w", err)
	}
	if len(out.Items) == 0 || out.Items[0].ID == "" {
		return nil, errors.New("上传响应缺少文件信息")
	}
	return &out.Items[0], nil
}

// DownloadFile 把服务端文件下载到本机目标路径。
func (c *Client) DownloadFile(ctx context.Context, token, fileID, dst string) error {
	if strings.TrimSpace(fileID) == "" {
		return errors.New("fileID 为空")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(agentFilesPath+"/"+url.PathEscape(fileID))+"?download=1", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("下载文件失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	file, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, resp.Body); err != nil {
		_ = file.Close()
		_ = os.Remove(dst)
		return err
	}
	return file.Close()
}

// NormalizeBaseURL 规范化服务端地址：补齐 http(s) 校验并去掉尾部斜杠。
func NormalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("请填写服务端地址")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("服务端地址需形如 http://127.0.0.1:8765")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}
