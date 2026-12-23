package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
)

type failingLoginVerifier struct{}

func (failingLoginVerifier) VerifyLogin(context.Context, string, string) (string, string, error) {
	return "", "", errors.New("invalid credentials")
}

type fixedLoginVerifier struct {
	userID string
	token  string
}

func (v fixedLoginVerifier) VerifyLogin(context.Context, string, string) (string, string, error) {
	return v.userID, v.token, nil
}

func newLoginTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	msgBus := common.NewMessageBus(4)
	t.Cleanup(func() { _ = msgBus.Close() })
	if opts.Config == nil {
		opts.Config = &config.WebSocketConfig{Enabled: true, SendBuffer: 8}
	}
	opts.Bus = msgBus
	if opts.Authenticator == nil {
		// 模拟 EDP 校验：只认 MockLoginVerifier 签发的 edp-token-<userID>。
		opts.Authenticator = func(token string) (string, string, bool) {
			if strings.HasPrefix(token, "edp-token-") {
				return strings.TrimPrefix(token, "edp-token-"), "", true
			}
			return "", "", false
		}
	}
	if opts.LoginVerifier == nil {
		opts.LoginVerifier = MockLoginVerifier{IssueToken: func(userID string) (string, error) {
			return "edp-token-" + userID, nil
		}}
	}
	return New(opts)
}

func postLogin(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, s.loginPath(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.handleLogin(rec, req)
	return rec
}

func TestLoginIssuesEDPTokenAcceptedByAuthenticate(t *testing.T) {
	s := newLoginTestServer(t, Options{})
	rec := postLogin(t, s, `{"username":"alice","password":"secret"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("登录状态 = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp LoginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Token != "edp-token-alice" || resp.UserID != "alice" {
		t.Fatalf("登录响应 = %+v", resp)
	}

	// 登录拿到的 token 走既有 Authenticator（生产为 EDP /login/userInfo）校验
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set("Authorization", "Bearer "+resp.Token)
	userID, _, ok := s.authenticate(req)
	if !ok || userID != "alice" {
		t.Fatalf("authenticate = %q ok=%v", userID, ok)
	}

	// query 传 token 同样有效（页面注入使用）
	req = httptest.NewRequest(http.MethodGet, "/ws?token="+resp.Token, nil)
	if userID, _, ok = s.authenticate(req); !ok || userID != "alice" {
		t.Fatalf("query authenticate = %q ok=%v", userID, ok)
	}
}

func TestLoginRejectsEmptyCredentials(t *testing.T) {
	s := newLoginTestServer(t, Options{})
	for _, body := range []string{
		`{"username":"","password":"secret"}`,
		`{"username":"alice","password":""}`,
		`{"username":"   ","password":"secret"}`,
		`not-json`,
	} {
		rec := postLogin(t, s, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400", body, rec.Code)
		}
	}
}

func TestLoginRejectsVerifierFailureAndInvalidUserID(t *testing.T) {
	s := newLoginTestServer(t, Options{LoginVerifier: failingLoginVerifier{}})
	rec := postLogin(t, s, `{"username":"alice","password":"wrong"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("校验失败状态 = %d, want 401", rec.Code)
	}
	var errBody protocol.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody.Code != protocol.CodeUnauthorized {
		t.Fatalf("错误体 = %+v err=%v", errBody, err)
	}

	// 签发方返回的 userID 不是合法用户标识：拒绝
	invalid := newLoginTestServer(t, Options{LoginVerifier: fixedLoginVerifier{userID: "bad user", token: "tk"}})
	rec = postLogin(t, invalid, `{"username":"alice","password":"secret"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 userID 状态 = %d, want 400", rec.Code)
	}

	// 签发失败（如 EDP 不可达）：登录失败
	issueFailed := newLoginTestServer(t, Options{LoginVerifier: MockLoginVerifier{
		IssueToken: func(string) (string, error) { return "", errors.New("edp down") },
	}})
	rec = postLogin(t, issueFailed, `{"username":"alice","password":"secret"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("签发失败状态 = %d, want 401", rec.Code)
	}
}
