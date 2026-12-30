// 本文件实现本机 app 的账号密码登录：POST /ws/login。
//
// 登录成功后返回访问凭证（token），本机 app 后续用它访问 /ws/agent、/ws/agent/files；
// 页面执行器注入同一个 token 后也能连 /ws。
//
// 账号密码校验与凭证签发通过 LoginVerifier 抽象：
//   - 当前默认 MockLoginVerifier：不校验密码，直接调用 mcp/edp 按用户名签发 token；
//     签发的 token 由现有 Authenticator（EDP /login/userInfo）正常校验；
//   - 后续接入真实账号密码校验时，替换 server.Options.LoginVerifier 即可。

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/mcp/edp"
)

const maxLoginBodyBytes = 1 << 20

// LoginVerifier 校验账号密码并签发访问凭证。
//
// 返回 (userID, token, err)：userID 是系统用户标识（EmpID），token 用于后续 WS/HTTP 鉴权。
type LoginVerifier interface {
	VerifyLogin(ctx context.Context, username, password string) (userID string, token string, err error)
}

// MockLoginVerifier 开发期占位：不校验密码，直接调用 mcp/edp 按用户名签发 token。
//
// TODO: 接入真实账号密码校验时替换 Options.LoginVerifier（例如先验证密码再签发 token）。
type MockLoginVerifier struct {
	// IssueToken 可注入自定义签发函数（测试用）；为空时调用 edp.GetToken。
	IssueToken func(userID string) (string, error)
}

// VerifyLogin 实现 LoginVerifier。
func (v MockLoginVerifier) VerifyLogin(_ context.Context, username, _ string) (string, string, error) {
	userID := strings.TrimSpace(username)
	if userID == "" {
		return "", "", errors.New("账号不能为空")
	}
	issue := v.IssueToken
	if issue == nil {
		issue = func(userID string) (string, error) {
			return edp.GetToken(userID, true)
		}
	}
	token, err := issue(userID)
	if err != nil {
		return "", "", err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", "", errors.New("登录返回空 token")
	}
	return userID, token, nil
}

// LoginRequest 登录请求体。
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoginResponse 登录成功响应体；Token 即后续访问 WS/HTTP 的凭证。
type LoginResponse struct {
	Token string `json:"token"`
	// UserID 系统用户标识（EmpID）
	UserID string `json:"userID"`
	// ExpiresAt 毫秒时间戳；0 表示由签发方（EDP）决定有效期
	ExpiresAt int64 `json:"expiresAt,omitempty"`
}

// loginPath 登录端点：/ws -> /ws/login。
func (s *Server) loginPath() string {
	return strings.TrimSuffix(s.cfg.Path, "/") + "/login"
}

// handleLogin 处理账号密码登录并返回凭证。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBodyBytes)
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, protocol.CodeBadRequest, "登录参数解析失败")
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeJSONError(w, http.StatusBadRequest, protocol.CodeBadRequest, "账号和密码不能为空")
		return
	}

	userID, token, err := s.opts.LoginVerifier.VerifyLogin(r.Context(), username, req.Password)
	if err != nil {
		s.log.Warn("login failed", "username", username, "error", err)
		writeJSONError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "账号或密码错误")
		return
	}
	if !validUserID(userID) {
		writeJSONError(w, http.StatusBadRequest, protocol.CodeBadRequest, "账号解析结果不是合法用户标识")
		return
	}
	writeJSON(w, http.StatusOK, LoginResponse{Token: token, UserID: userID})
}
