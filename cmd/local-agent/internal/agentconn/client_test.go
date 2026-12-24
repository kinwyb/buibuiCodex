package agentconn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

type testHandler struct {
	hello        *agentprotocol.Hello
	ackCh        chan *agentprotocol.HelloAck
	startCh      chan agentprotocol.TurnStart
	steerCh      chan agentprotocol.TurnSteer
	cancelCh     chan struct{}
	turnAckCh    chan string
	abortCh      chan agentprotocol.TurnAbort
	approvalCh   chan agentprotocol.ApprovalRespond
	userInputCh  chan agentprotocol.UserInputRespond
	toolResultCh chan agentprotocol.ToolResult
	discCh       chan error
	sessions     []agentprotocol.ExecutorSession
	filesList    agentprotocol.FilesListResult
	filesStat    agentprotocol.FilesStatResult
	filesRead    agentprotocol.FilesReadResult
}

func newTestHandler() *testHandler {
	return &testHandler{
		hello: &agentprotocol.Hello{
			Version: agentprotocol.Version,
			Agents:  []agentprotocol.AgentProfile{{Profile: "codex", Name: "本机 Codex", Default: true}},
			Runner:  &agentprotocol.RunnerState{},
		},
		ackCh:        make(chan *agentprotocol.HelloAck, 1),
		startCh:      make(chan agentprotocol.TurnStart, 1),
		steerCh:      make(chan agentprotocol.TurnSteer, 1),
		cancelCh:     make(chan struct{}, 1),
		turnAckCh:    make(chan string, 1),
		abortCh:      make(chan agentprotocol.TurnAbort, 1),
		approvalCh:   make(chan agentprotocol.ApprovalRespond, 1),
		userInputCh:  make(chan agentprotocol.UserInputRespond, 1),
		toolResultCh: make(chan agentprotocol.ToolResult, 1),
		discCh:       make(chan error, 1),
		sessions:     []agentprotocol.ExecutorSession{{ViewerID: "twin-u1", State: "open"}},
	}
}

func (h *testHandler) Hello() *agentprotocol.Hello            { return h.hello }
func (h *testHandler) OnHelloAck(ack *agentprotocol.HelloAck) { h.ackCh <- ack }
func (h *testHandler) OnTurnStart(_ *agentprotocol.Envelope, data agentprotocol.TurnStart) {
	h.startCh <- data
}
func (h *testHandler) OnTurnSteer(_ *agentprotocol.Envelope, data agentprotocol.TurnSteer) {
	h.steerCh <- data
}
func (h *testHandler) OnTurnCancel(*agentprotocol.Envelope)  { h.cancelCh <- struct{}{} }
func (h *testHandler) OnTurnAck(env *agentprotocol.Envelope) { h.turnAckCh <- env.ReqID }
func (h *testHandler) OnTurnAbort(env *agentprotocol.Envelope, data agentprotocol.TurnAbort) {
	data.Reason = env.ReqID + ":" + data.Reason
	h.abortCh <- data
}
func (h *testHandler) OnApprovalRespond(_ *agentprotocol.Envelope, data agentprotocol.ApprovalRespond) {
	h.approvalCh <- data
}
func (h *testHandler) OnUserInputRespond(_ *agentprotocol.Envelope, data agentprotocol.UserInputRespond) {
	h.userInputCh <- data
}
func (h *testHandler) OnToolResult(_ *agentprotocol.Envelope, data agentprotocol.ToolResult) {
	h.toolResultCh <- data
}
func (h *testHandler) OnExecutorOpen(*agentprotocol.Envelope, agentprotocol.ExecutorOpen)   {}
func (h *testHandler) OnExecutorClose(*agentprotocol.Envelope, agentprotocol.ExecutorClose) {}
func (h *testHandler) OnExecutorSessions() []agentprotocol.ExecutorSession {
	return h.sessions
}
func (h *testHandler) OnFilesList(*agentprotocol.Envelope, agentprotocol.FilesListRequest) agentprotocol.FilesListResult {
	return h.filesList
}
func (h *testHandler) OnFilesStat(*agentprotocol.Envelope, agentprotocol.FilesStatRequest) agentprotocol.FilesStatResult {
	return h.filesStat
}
func (h *testHandler) OnFilesRead(*agentprotocol.Envelope, agentprotocol.FilesReadRequest) agentprotocol.FilesReadResult {
	return h.filesRead
}
func (h *testHandler) OnDisconnected(err error) { h.discCh <- err }

func readServerFrame(t *testing.T, conn *websocket.Conn) *agentprotocol.Envelope {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("服务端读取帧失败: %v", err)
	}
	env, err := agentprotocol.Decode(raw)
	if err != nil {
		t.Fatalf("解析帧失败: %v", err)
	}
	return env
}

func writeServerFrame(t *testing.T, conn *websocket.Conn, env *agentprotocol.Envelope) {
	t.Helper()
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := conn.WriteJSON(env); err != nil {
		t.Fatalf("服务端写帧失败: %v", err)
	}
}

func waitChan[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("等待 %s 超时", what)
		var zero T
		return zero
	}
}

func TestClientHelloTurnToolsAndControlFrames(t *testing.T) {
	connCh := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent" || r.URL.Query().Get("token") != "tk-1" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- conn
	}))
	defer server.Close()

	handler := newTestHandler()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/agent?token=tk-1"
	client := New(wsURL, handler, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- client.Run(ctx) }()

	serverConn := waitChan(t, connCh, "客户端连接")
	defer serverConn.Close()

	// 1) hello / hello.ack
	hello := readServerFrame(t, serverConn)
	if hello.Type != agentprotocol.TypeHello {
		t.Fatalf("首帧 = %+v", hello)
	}
	ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
	ack.WithData(&agentprotocol.HelloAck{
		UserID:   "u1",
		ViewerID: "twin-u1",
		Agents:   []agentprotocol.AgentBinding{{Profile: "codex", AgentID: "local:u1:codex"}},
	})
	writeServerFrame(t, serverConn, ack)
	gotAck := waitChan(t, handler.ackCh, "hello.ack")
	if len(gotAck.Agents) != 1 || gotAck.Agents[0].AgentID != "local:u1:codex" {
		t.Fatalf("ack = %+v", gotAck)
	}

	// 2) ping / pong
	ping := agentprotocol.NewEnvelope(agentprotocol.TypePing)
	writeServerFrame(t, serverConn, ping)
	pong := readServerFrame(t, serverConn)
	if pong.Type != agentprotocol.TypePong || pong.ReplyTo != ping.ID {
		t.Fatalf("pong = %+v", pong)
	}

	// 3) executor.sessions 自动回执
	sessionsReq := agentprotocol.NewEnvelope(agentprotocol.TypeExecutorSessions)
	writeServerFrame(t, serverConn, sessionsReq)
	sessionsResp := readServerFrame(t, serverConn)
	if sessionsResp.Type != agentprotocol.TypeExecutorSessionsResult || sessionsResp.ReplyTo != sessionsReq.ID {
		t.Fatalf("sessions 回执 = %+v", sessionsResp)
	}
	var sessionData agentprotocol.ExecutorSessionsResult
	_ = sessionsResp.DecodeData(&sessionData)
	if len(sessionData.Sessions) != 1 || sessionData.Sessions[0].ViewerID != "twin-u1" {
		t.Fatalf("sessions = %+v", sessionData.Sessions)
	}

	// 3.1) files.list / files.stat / files.read 回执
	handler.filesList = agentprotocol.FilesListResult{
		Roots: []files.Root{{Container: "/workspace", Exists: true}},
		Path:  "/workspace",
		Items: []files.Entry{{Name: "a.txt", Path: "/workspace/a.txt", Size: 3}},
	}
	filesListReq := agentprotocol.NewEnvelope(agentprotocol.TypeFilesList)
	filesListReq.AgentID = "local:u1:codex"
	filesListReq.WithData(&agentprotocol.FilesListRequest{Path: "/workspace"})
	writeServerFrame(t, serverConn, filesListReq)
	filesListResp := readServerFrame(t, serverConn)
	if filesListResp.Type != agentprotocol.TypeFilesListResult ||
		filesListResp.ReplyTo != filesListReq.ID ||
		filesListResp.AgentID != "local:u1:codex" {
		t.Fatalf("files.list 回执 = %+v", filesListResp)
	}
	var listData agentprotocol.FilesListResult
	_ = filesListResp.DecodeData(&listData)
	if len(listData.Roots) != 1 || len(listData.Items) != 1 || listData.Items[0].Name != "a.txt" {
		t.Fatalf("files.list data = %+v", listData)
	}

	// 空目录必须编码成 []，不能省略成 null（前端会直接把 null 当数组展开）。
	handler.filesList = agentprotocol.FilesListResult{Roots: []files.Root{}, Items: []files.Entry{}}
	emptyListReq := agentprotocol.NewEnvelope(agentprotocol.TypeFilesList)
	emptyListReq.AgentID = "local:u1:codex"
	emptyListReq.WithData(&agentprotocol.FilesListRequest{Path: "/tmp"})
	writeServerFrame(t, serverConn, emptyListReq)
	emptyListResp := readServerFrame(t, serverConn)
	if !strings.Contains(string(emptyListResp.Data), `"roots":[]`) ||
		!strings.Contains(string(emptyListResp.Data), `"items":[]`) {
		t.Fatalf("空目录应编码为 []，实际 %s", emptyListResp.Data)
	}

	handler.filesStat = agentprotocol.FilesStatResult{Entry: &files.Entry{Name: "a.txt", Size: 3}}
	filesStatReq := agentprotocol.NewEnvelope(agentprotocol.TypeFilesStat)
	filesStatReq.AgentID = "local:u1:codex"
	filesStatReq.WithData(&agentprotocol.FilesStatRequest{Path: "/workspace/a.txt"})
	writeServerFrame(t, serverConn, filesStatReq)
	filesStatResp := readServerFrame(t, serverConn)
	if filesStatResp.Type != agentprotocol.TypeFilesStatResult || filesStatResp.ReplyTo != filesStatReq.ID {
		t.Fatalf("files.stat 回执 = %+v", filesStatResp)
	}
	var statData agentprotocol.FilesStatResult
	_ = filesStatResp.DecodeData(&statData)
	if statData.Entry == nil || statData.Entry.Name != "a.txt" {
		t.Fatalf("files.stat data = %+v", statData)
	}

	handler.filesRead = agentprotocol.FilesReadResult{Entry: &files.Entry{Name: "a.txt", Size: 3}, FileID: "file-1"}
	filesReadReq := agentprotocol.NewEnvelope(agentprotocol.TypeFilesRead)
	filesReadReq.AgentID = "local:u1:codex"
	filesReadReq.WithData(&agentprotocol.FilesReadRequest{Path: "/workspace/a.txt"})
	writeServerFrame(t, serverConn, filesReadReq)
	filesReadResp := readServerFrame(t, serverConn)
	if filesReadResp.Type != agentprotocol.TypeFilesReadResult || filesReadResp.ReplyTo != filesReadReq.ID {
		t.Fatalf("files.read 回执 = %+v", filesReadResp)
	}
	var readData agentprotocol.FilesReadResult
	_ = filesReadResp.DecodeData(&readData)
	if readData.FileID != "file-1" || readData.Entry == nil || readData.Entry.Name != "a.txt" {
		t.Fatalf("files.read data = %+v", readData)
	}

	// 4) turn.start / steer / cancel / approval / user_input 分发
	startEnv := agentprotocol.NewEnvelope(agentprotocol.TypeTurnStart)
	startEnv.AgentID = "local:u1:codex"
	startEnv.ReqID = "req-1"
	startEnv.WithData(&agentprotocol.TurnStart{SessionID: "s-1", Content: "你好"})
	writeServerFrame(t, serverConn, startEnv)
	if data := waitChan(t, handler.startCh, "turn.start"); data.Content != "你好" || data.SessionID != "s-1" {
		t.Fatalf("turn.start = %+v", data)
	}

	steerEnv := agentprotocol.NewEnvelope(agentprotocol.TypeTurnSteer)
	steerEnv.ReqID = "req-1"
	steerEnv.WithData(&agentprotocol.TurnSteer{Content: "追加"})
	writeServerFrame(t, serverConn, steerEnv)
	if data := waitChan(t, handler.steerCh, "turn.steer"); data.Content != "追加" {
		t.Fatalf("turn.steer = %+v", data)
	}

	writeServerFrame(t, serverConn, agentprotocol.NewEnvelope(agentprotocol.TypeTurnCancel))
	waitChan(t, handler.cancelCh, "turn.cancel")

	ackEnv := agentprotocol.NewEnvelope(agentprotocol.TypeTurnAck)
	ackEnv.ReqID = "req-1"
	writeServerFrame(t, serverConn, ackEnv)
	if got := waitChan(t, handler.turnAckCh, "turn.ack"); got != "req-1" {
		t.Fatalf("turn.ack reqID = %q", got)
	}

	abortEnv := agentprotocol.NewEnvelope(agentprotocol.TypeTurnAbort)
	abortEnv.ReqID = "req-9"
	abortEnv.WithData(&agentprotocol.TurnAbort{Reason: "gone"})
	writeServerFrame(t, serverConn, abortEnv)
	if got := waitChan(t, handler.abortCh, "turn.abort"); got.Reason != "req-9:gone" {
		t.Fatalf("turn.abort = %+v", got)
	}

	apprEnv := agentprotocol.NewEnvelope(agentprotocol.TypeApprovalRespond)
	apprEnv.WithData(&agentprotocol.ApprovalRespond{RequestID: "42", Decision: "accept"})
	writeServerFrame(t, serverConn, apprEnv)
	if data := waitChan(t, handler.approvalCh, "approval.respond"); data.RequestID != "42" {
		t.Fatalf("approval = %+v", data)
	}

	uiEnv := agentprotocol.NewEnvelope(agentprotocol.TypeUserInputRespond)
	uiEnv.WithData(&agentprotocol.UserInputRespond{RequestID: "q-1", Answers: map[string][]string{"id": {"A"}}})
	writeServerFrame(t, serverConn, uiEnv)
	if data := waitChan(t, handler.userInputCh, "user_input.respond"); data.RequestID != "q-1" {
		t.Fatalf("user_input = %+v", data)
	}

	// 5) 客户端上报事件 / 完成 / 工具调用
	ev := messages.NewEvent(messages.EventMessageDelta)
	ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
	if err := client.SendTurnEvent("local:u1:codex", "req-1", ev); err != nil {
		t.Fatalf("SendTurnEvent error = %v", err)
	}
	eventEnv := readServerFrame(t, serverConn)
	if eventEnv.Type != agentprotocol.TypeTurnEvent || eventEnv.AgentID != "local:u1:codex" || eventEnv.ReqID != "req-1" {
		t.Fatalf("turn.event = %+v", eventEnv)
	}

	if err := client.SendToolCall("local:u1:codex", "req-1", &agentprotocol.ToolCall{CallID: "call-1", Name: "ui_observe"}); err != nil {
		t.Fatalf("SendToolCall error = %v", err)
	}
	toolCallEnv := readServerFrame(t, serverConn)
	if toolCallEnv.Type != agentprotocol.TypeToolCall {
		t.Fatalf("tool.call = %+v", toolCallEnv)
	}
	toolResult := agentprotocol.NewEnvelope(agentprotocol.TypeToolResult)
	toolResult.WithData(&agentprotocol.ToolResult{CallID: "call-1", Result: "snapshot"})
	writeServerFrame(t, serverConn, toolResult)
	if data := waitChan(t, handler.toolResultCh, "tool.result"); data.Result != "snapshot" {
		t.Fatalf("tool.result = %+v", data)
	}

	if err := client.SendTurnCompleted("local:u1:codex", "req-1", nil); err != nil {
		t.Fatalf("SendTurnCompleted error = %v", err)
	}
	completedEnv := readServerFrame(t, serverConn)
	if completedEnv.Type != agentprotocol.TypeTurnCompleted {
		t.Fatalf("turn.completed = %+v", completedEnv)
	}

	// 6) 服务端断开 -> OnDisconnected；随后取消 ctx 结束 Run
	_ = serverConn.Close()
	waitChan(t, handler.discCh, "断线通知")
	cancel()
	select {
	case <-runDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Run 未退出")
	}
}
