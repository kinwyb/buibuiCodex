package protocol

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestEnvelopeRoundTrip(t *testing.T) {
	env := NewEnvelope(KindAgent, string(messages.EventMessageDelta)).
		WithSession("s1", "r1").
		WithChunk(3).
		WithData(&AgentData{Event: "message_delta", Delta: true, Content: "你好"})

	raw := EncodeEnvelope(env)
	if raw == nil {
		t.Fatal("EncodeEnvelope 返回 nil")
	}

	got, body := DecodeEnvelope(raw)
	if body != nil {
		t.Fatalf("解码失败: %+v", body)
	}
	if got.Kind != KindAgent || got.Type != "message_delta" {
		t.Fatalf("kind/type 不符合预期: %s/%s", got.Kind, got.Type)
	}
	if got.SessionID != "s1" || got.ReqID != "r1" || got.Chunk != 3 {
		t.Fatalf("会话字段不符合预期: %+v", got)
	}

	var data AgentData
	if err := got.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	if data.Content != "你好" || !data.Delta {
		t.Fatalf("载荷不符合预期: %+v", data)
	}
}

func TestDecodeEnvelopeRejects(t *testing.T) {
	cases := map[string]string{
		"非法 JSON": "not-json",
		"缺少 ID":   `{"v":1,"kind":"client","type":"ping"}`,
		"缺少 kind": `{"v":1,"id":"x","type":"ping"}`,
		"非法 kind": `{"v":1,"id":"x","kind":"unknown","type":"ping"}`,
		"缺少 type": `{"v":1,"id":"x","kind":"client"}`,
		"协议版本不符":  `{"v":99,"id":"x","kind":"client","type":"ping"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, body := DecodeEnvelope([]byte(raw)); body == nil {
				t.Fatalf("期望校验失败，实际通过: %s", raw)
			}
		})
	}
}

func TestIsDelta(t *testing.T) {
	if !IsDelta(KindAgent, string(messages.EventMessageDelta)) {
		t.Fatal("message_delta 应视为增量消息")
	}
	if IsDelta(KindAgent, string(messages.EventMessageCompleted)) {
		t.Fatal("message_completed 不应视为增量消息")
	}
	if IsDelta(KindSystem, TypePong) {
		t.Fatal("system 消息不参与增量丢弃")
	}
}

func TestKindIsValid(t *testing.T) {
	for _, k := range []Kind{KindAgent, KindSystem, KindClient, KindCron, KindNotice, KindUI} {
		if !k.IsValid() {
			t.Fatalf("%s 应为合法 kind", k)
		}
	}
	if Kind("unknown").IsValid() {
		t.Fatal("未知 kind 不应通过校验")
	}
}

func TestExecutorProtocolPayloads(t *testing.T) {
	ready := &ExecutorReadyData{
		TargetID:      "tab-7",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
		Capabilities:  []string{"ui.observe", "ui.act"},
	}
	env := NewEnvelope(KindClient, TypeExecutorReady).WithData(ready)
	raw := EncodeEnvelope(env)
	if raw == nil {
		t.Fatal("执行器 ready 信封编码失败")
	}
	got, body := DecodeEnvelope(raw)
	if body != nil {
		t.Fatalf("执行器 ready 信封解码失败: %+v", body)
	}
	var gotReady ExecutorReadyData
	if err := got.DecodeData(&gotReady); err != nil {
		t.Fatalf("解析执行器 ready 失败: %v", err)
	}
	if got.Type != TypeExecutorReady || gotReady.TargetID != "tab-7" || !gotReady.UIReady {
		t.Fatalf("执行器 ready 协议不一致: %+v %+v", got, gotReady)
	}

	uiReq := NewEnvelope(KindUI, TypeUIRequest).WithData(&UIRequestData{
		Op:       "observe",
		TargetID: "tab-7",
		Mode:     "read",
	})
	var gotUI UIRequestData
	if err := uiReq.DecodeData(&gotUI); err != nil {
		t.Fatalf("解析 UI 请求失败: %v", err)
	}
	if gotUI.TargetID != "tab-7" || gotUI.Mode != "read" {
		t.Fatalf("UI 请求目标或模式丢失: %+v", gotUI)
	}

	if TypeExecutorUnready != "executor.unready" ||
		TypeExecutorRevoked != "executor.revoked" ||
		CodeExecutorBusy != "executor_busy" {
		t.Fatal("执行器协议常量值不符合 SPEC")
	}
}
