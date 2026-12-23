package server

import (
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/filestore"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
)

type serverTestRegistrar struct {
	mu           sync.Mutex
	registered   []string
	unregistered []string
}

func (r *serverTestRegistrar) RegisterRemoteAgent(agent *remote.Agent) {
	r.mu.Lock()
	r.registered = append(r.registered, agent.AgentID())
	r.mu.Unlock()
}

func (r *serverTestRegistrar) UnregisterRemoteAgent(agentID string) {
	r.mu.Lock()
	r.unregistered = append(r.unregistered, agentID)
	r.mu.Unlock()
}

func (r *serverTestRegistrar) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.registered), len(r.unregistered)
}

func TestAgentWebSocketHandshakeAndAuth(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	reg := &serverTestRegistrar{}
	hub := remote.NewHub(reg, nil)
	s := New(Options{
		Config:        &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Bus:           msgBus,
		Agents:        fakeAgents{"codex"},
		Authenticator: tokenAuthenticator,
		AgentHub:      hub,
	})

	mux := http.NewServeMux()
	mux.HandleFunc(s.agentPath(), s.handleAgentWebSocket)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	// 无效 token 拒绝升级
	_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/agent?token=bad_token!", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无效 token 应返回 401，resp=%+v err=%v", resp, err)
	}

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/agent?token=u1", nil)
	if err != nil {
		t.Fatalf("握手失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	hello := agentprotocol.NewEnvelope(agentprotocol.TypeHello)
	hello.WithData(&agentprotocol.Hello{
		Version: agentprotocol.Version,
		Agents: []agentprotocol.AgentProfile{{
			Profile: "codex", Name: "本机 Codex", Driver: "codex", Default: true,
		}},
		Runner: &agentprotocol.RunnerState{Enabled: true},
	})
	if err := conn.WriteJSON(hello); err != nil {
		t.Fatalf("发送 hello 失败: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("读取 hello.ack 失败: %v", err)
	}
	ackEnv, err := agentprotocol.Decode(raw)
	if err != nil || ackEnv.Type != agentprotocol.TypeHelloAck || ackEnv.ReplyTo != hello.ID {
		t.Fatalf("hello.ack 帧 = %+v err=%v", ackEnv, err)
	}
	var ack agentprotocol.HelloAck
	if err := ackEnv.DecodeData(&ack); err != nil {
		t.Fatal(err)
	}
	if ack.UserID != "u1" || ack.ViewerID != "twin-u1" {
		t.Fatalf("hello.ack = %+v", ack)
	}
	if len(ack.Agents) != 1 || ack.Agents[0].AgentID != "local:u1:codex" {
		t.Fatalf("hello.ack agents = %+v", ack.Agents)
	}
	if registered, _ := reg.counts(); registered != 1 {
		t.Fatalf("registered = %d, want 1", registered)
	}

	// 连接断开后应注销本机 agent
	_ = conn.Close()
	waitForServer(t, func() bool {
		_, unregistered := reg.counts()
		return unregistered == 1
	})
}

func TestAgentTransferFilesRespectOwnership(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	store := filestore.New(t.TempDir(), time.Hour)
	s := New(Options{
		Config:        &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Bus:           msgBus,
		Agents:        fakeAgents{"codex"},
		Authenticator: tokenAuthenticator,
		Files:         store,
	})
	mux := http.NewServeMux()
	s.registerAgentTransferRoutes(mux)

	// PUT /ws/agent/files 上传原始字节
	req := httptest.NewRequest(http.MethodPut, "/ws/agent/files?name=report.txt", strings.NewReader("hello-agent"))
	req.Header.Set("Authorization", "Bearer u1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("上传状态 = %d body=%s", rec.Code, rec.Body.String())
	}
	var uploaded protocol.FileListData
	if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil || len(uploaded.Items) != 1 {
		t.Fatalf("上传响应 = %s err=%v", rec.Body.String(), err)
	}
	fileID := uploaded.Items[0].ID

	// 本人下载
	req = httptest.NewRequest(http.MethodGet, "/ws/agent/files/"+fileID+"?download=1", nil)
	req.Header.Set("Authorization", "Bearer u1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello-agent" {
		t.Fatalf("下载状态 = %d body=%q", rec.Code, rec.Body.String())
	}

	// 他人下载被拒绝
	req = httptest.NewRequest(http.MethodGet, "/ws/agent/files/"+fileID, nil)
	req.Header.Set("Authorization", "Bearer u2")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("越权下载状态 = %d body=%s", rec.Code, rec.Body.String())
	}

	// POST multipart 上传（本机产出文件走同一入口）
	var body strings.Builder
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "out.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, "from-agent")
	_ = writer.Close()
	req = httptest.NewRequest(http.MethodPost, "/ws/agent/files", strings.NewReader(body.String()))
	req.Header.Set("Authorization", "Bearer u1")
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart 上传状态 = %d body=%s", rec.Code, rec.Body.String())
	}
}

func waitForServer(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待条件超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
