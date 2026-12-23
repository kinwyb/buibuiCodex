package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// TestStartRegistersLoginAgentAndFileRoutes 验证 Start 组装的 HTTP 路由：
// 登录、本机 agent 文件转发、以及 agent 工作区浏览（曾因注册函数改名误接）。
func TestStartRegistersLoginAgentAndFileRoutes(t *testing.T) {
	msgBus := common.NewMessageBus(8)
	t.Cleanup(func() { _ = msgBus.Close() })
	port := freeServerPort(t)

	agentFS := &fakeAgentFS{agents: map[string]*files.AgentFS{}}
	s := New(Options{
		Config: &config.WebSocketConfig{
			Enabled:    true,
			Host:       "127.0.0.1",
			Port:       port,
			Path:       "/ws",
			SendBuffer: 8,
			FileDir:    t.TempDir(),
			AgentFiles: true,
		},
		Delegation:    &config.DelegationConfig{Enabled: true},
		Bus:           msgBus,
		Agents:        fakeAgents{"codex"},
		AgentFiles:    agentFS,
		AgentHub:      remote.NewHub(nil, nil),
		Authenticator: tokenAuthenticator,
		// 测试不访问真实 EDP：按用户名签发固定 token，tokenAuthenticator 会把 token 当 userID
		LoginVerifier: MockLoginVerifier{IssueToken: func(userID string) (string, error) {
			return userID, nil
		}},
	})
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	})
	waitServerTCP(t, port)
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	// 登录端点
	resp, err := http.Post(base+"/ws/login", "application/json", strings.NewReader(`{"username":"u1","password":"pw"}`))
	if err != nil {
		t.Fatalf("登录请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录状态 = %d", resp.StatusCode)
	}
	var login LoginResponse
	if err := json.NewDecoder(resp.Body).Decode(&login); err != nil || login.Token == "" || login.UserID != "u1" {
		t.Fatalf("登录响应 = %+v err=%v", login, err)
	}

	// 本机 agent 文件转发（PUT -> 200）
	req, _ := http.NewRequest(http.MethodPut, base+"/ws/agent/files?name=a.txt", strings.NewReader("hello"))
	req.Header.Set("Authorization", "Bearer "+login.Token)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("上传请求失败: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("本机文件上传状态 = %d", resp2.StatusCode)
	}

	// agent 工作区浏览端点仍正确注册
	req, _ = http.NewRequest(http.MethodGet, base+"/ws/agents", nil)
	req.Header.Set("Authorization", "Bearer "+login.Token)
	resp3, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("工作区请求失败: %v", err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("agent 工作区端点状态 = %d, want 200", resp3.StatusCode)
	}
}

func freeServerPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func waitServerTCP(t *testing.T, port int) {
	t.Helper()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server not ready at %s: %v", addr, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
