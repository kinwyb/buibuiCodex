package server

import (
	"context"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
)

func executorTestServer(t *testing.T) *Server {
	t.Helper()
	msgBus := common.NewMessageBus(8)
	t.Cleanup(func() { msgBus.Close() })
	return New(Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: true},
		Bus:        msgBus,
		Agents:     fakeAgents{"codex"},
		Channel:    "ws",
		Authenticator: func(string) (string, string, bool) {
			return "u1", "c1", true
		},
		UIRequestTimeout: 2 * time.Second,
	})
}

func readHello(t *testing.T, conn *websocket.Conn) protocol.HelloData {
	t.Helper()
	var hello protocol.HelloData
	if err := readEnvelope(t, conn).DecodeData(&hello); err != nil {
		t.Fatalf("解析 hello 失败: %v", err)
	}
	return hello
}

func sendExecutorReady(t *testing.T, conn *websocket.Conn, data protocol.ExecutorReadyData) *protocol.Envelope {
	t.Helper()
	req := protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorReady).WithData(&data)
	if err := conn.WriteJSON(req); err != nil {
		t.Fatalf("发送 executor.ready 失败: %v", err)
	}
	return readEnvelope(t, conn)
}

func TestExecutorReadyRequiresEnabledPageBridge(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	t.Cleanup(func() { msgBus.Close() })
	s := New(Options{
		Config:  &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Bus:     msgBus,
		Agents:  fakeAgents{"codex"},
		Channel: "ws",
		Authenticator: func(string) (string, string, bool) {
			return "u1", "c1", true
		},
	})
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	hello := readHello(t, conn)
	if hello.DigitalTwin == nil || hello.DigitalTwin.Enabled {
		t.Fatalf("未配置 delegation 时 hello 应明确关闭: %+v", hello.DigitalTwin)
	}
	env := sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})
	var body protocol.ErrorBody
	if err := env.DecodeData(&body); err != nil {
		t.Fatalf("解析错误失败: %v", err)
	}
	if body.Code != protocol.CodeDigitalTwinDisabled {
		t.Fatalf("应返回 digital_twin_disabled，实际 %+v", body)
	}
}

func TestExecutorReadyRejectsTargetMismatch(t *testing.T) {
	s := executorTestServer(t)
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, conn)
	env := sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-b",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})
	var body protocol.ErrorBody
	if err := env.DecodeData(&body); err != nil {
		t.Fatalf("解析错误失败: %v", err)
	}
	if body.Code != protocol.CodeExecutorTargetMismatch {
		t.Fatalf("targetID 不一致应被拒绝，实际 %+v", body)
	}
}

func TestExecutorReadyRejectsUnknownMode(t *testing.T) {
	s := executorTestServer(t)
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, conn)
	env := sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "write",
		UIReady:       true,
		BridgeVersion: 1,
	})
	var body protocol.ErrorBody
	if err := env.DecodeData(&body); err != nil {
		t.Fatalf("解析错误失败: %v", err)
	}
	if body.Code != protocol.CodeBadRequest {
		t.Fatalf("未知模式应被拒绝，实际 %+v", body)
	}
}

func TestExecutorReadyTakeoverAndTargetedUI(t *testing.T) {
	s := executorTestServer(t)
	first := dial(t, s, "?token=tk&viewerID=viewer-a")
	second := dial(t, s, "?token=tk&viewerID=viewer-b")
	if hello := readHello(t, first); hello.DigitalTwin == nil || !hello.DigitalTwin.Enabled {
		t.Fatalf("首个连接 hello 应启用数字分身: %+v", hello.DigitalTwin)
	}
	_ = readHello(t, second)

	env := sendExecutorReady(t, first, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "read",
		UIReady:       false,
		BridgeVersion: 1,
	})
	var readyErr protocol.ErrorBody
	if err := env.DecodeData(&readyErr); err != nil || readyErr.Code != protocol.CodeExecutorNotReady {
		t.Fatalf("页面桥未就绪应被拒绝: body=%+v err=%v", readyErr, err)
	}

	env = sendExecutorReady(t, first, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})
	var ack protocol.AckData
	if err := env.DecodeData(&ack); err != nil || !ack.OK || ack.SessionID != "ws_u1_twin_viewer-a" {
		t.Fatalf("首个执行器 ready 失败: ack=%+v err=%v", ack, err)
	}

	if err := second.WriteJSON(protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorReady).WithData(&protocol.ExecutorReadyData{
		TargetID:      "viewer-b",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})); err != nil {
		t.Fatalf("第二个执行器 ready 发送失败: %v", err)
	}
	secondAck := readEnvelope(t, second)
	if secondAck.Type != protocol.TypeAck {
		t.Fatalf("第二个执行器应收到 ack，实际 %s", secondAck.Type)
	}
	revoked := readEnvelope(t, first)
	if revoked.Type != protocol.TypeExecutorRevoked {
		t.Fatalf("旧执行器应收到 revoked，实际 %s", revoked.Type)
	}
	if binding, ok := s.hub.ActiveExecutor("u1"); !ok || binding.TargetID != "viewer-b" {
		t.Fatalf("活动执行器应切换到第二个连接: %+v %v", binding, ok)
	}

	type result struct {
		resp *protocol.UIResponseData
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := s.RequestTarget(context.Background(), "ws_u1_twin_viewer-b", "viewer-b", &protocol.UIRequestData{Op: "observe"})
		done <- result{resp: resp, err: err}
	}()
	reqEnv := readEnvelope(t, second)
	var reqData protocol.UIRequestData
	if err := reqEnv.DecodeData(&reqData); err != nil {
		t.Fatalf("解析定向 ui.request 失败: %v", err)
	}
	if reqData.TargetID != "viewer-b" {
		t.Fatalf("定向请求应携带 targetID，实际 %+v", reqData)
	}

	wrongReply := protocol.NewEnvelope(protocol.KindClient, protocol.TypeUIResponse)
	wrongReply.ReplyTo = reqEnv.ID
	wrongReply.SessionID = reqEnv.SessionID
	wrongReply.WithData(&protocol.UIResponseData{OK: true})
	if err := first.WriteJSON(wrongReply); err != nil {
		t.Fatalf("旧执行器发送伪造回执失败: %v", err)
	}
	wrongErr := readEnvelope(t, first)
	var forbidden protocol.ErrorBody
	if err := wrongErr.DecodeData(&forbidden); err != nil || forbidden.Code != protocol.CodeForbidden {
		t.Fatalf("非目标执行器回执应被拒绝: body=%+v err=%v", forbidden, err)
	}

	rightReply := protocol.NewEnvelope(protocol.KindClient, protocol.TypeUIResponse)
	rightReply.ReplyTo = reqEnv.ID
	rightReply.SessionID = reqEnv.SessionID
	rightReply.WithData(&protocol.UIResponseData{OK: true, Result: []byte(`"ok"`)})
	if err := second.WriteJSON(rightReply); err != nil {
		t.Fatalf("目标执行器回执失败: %v", err)
	}
	got := <-done
	if got.err != nil || got.resp == nil || !got.resp.OK {
		t.Fatalf("目标执行器回执应成功: resp=%+v err=%v", got.resp, got.err)
	}
}

func TestExecutorUnreadyIsIdempotent(t *testing.T) {
	s := executorTestServer(t)
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, conn)
	_ = sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})

	req := protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorUnready)
	if err := conn.WriteJSON(req); err != nil {
		t.Fatalf("发送 executor.unready 失败: %v", err)
	}
	if ack := readEnvelope(t, conn); ack.Type != protocol.TypeAck {
		t.Fatalf("unready 应返回 ack，实际 %s", ack.Type)
	}
	if err := conn.WriteJSON(req); err != nil {
		t.Fatalf("重复发送 executor.unready 失败: %v", err)
	}
	if ack := readEnvelope(t, conn); ack.Type != protocol.TypeAck {
		t.Fatalf("重复 unready 应幂等返回 ack，实际 %s", ack.Type)
	}
	if _, ok := s.hub.ActiveExecutor("u1"); ok {
		t.Fatal("unready 后不应保留活动执行器")
	}
}
