package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

func TestRegistryGroupsAndOrder(t *testing.T) {
	r := NewRegistry()
	if !r.Empty() {
		t.Fatal("新注册表应为空")
	}
	r.Register("base", "基础工具", NewBaseTool("t1", "d1", ToolInput{Type: "object"}, nil))
	r.Register("order", "订单工具", NewBaseTool("t2", "d2", ToolInput{Type: "object"}, nil))
	r.Register("base", "", NewBaseTool("t3", "d3", ToolInput{Type: "object"}, nil))

	groups := r.Groups()
	if len(groups) != 2 || groups[0].Namespace != "base" || groups[1].Namespace != "order" {
		t.Fatalf("工具组顺序不符: %+v", groups)
	}
	if groups[0].Desc != "基础工具" || len(groups[0].Tools) != 2 {
		t.Fatalf("同名命名空间应追加工具并保留描述: %+v", groups[0])
	}
	if group, ok := r.Group("order"); !ok || len(group.Tools) != 1 {
		t.Fatalf("按命名空间取组失败: %+v", group)
	}
	if r.Empty() {
		t.Fatal("注册后不应为空")
	}
}

func TestBaseToolExecute(t *testing.T) {
	plain := NewBaseTool("echo", "回声", ToolInput{Type: "object"},
		func(_ context.Context, params map[string]any) (string, error) {
			name, _ := params["name"].(string)
			return "hi " + name, nil
		})
	got, err := plain.Execute(context.Background(), nil, map[string]any{"name": "bob"})
	if err != nil || got != "hi bob" {
		t.Fatalf("BaseTool 执行不符: %q %v", got, err)
	}

	withState := NewBaseToolWithState("session", "会话", ToolInput{Type: "object"},
		func(_ context.Context, state *common.AgentMessage, _ map[string]any) (string, error) {
			return state.SessionID, nil
		})
	got, err = withState.Execute(context.Background(), &common.AgentMessage{SessionID: "s-1"}, nil)
	if err != nil || got != "s-1" {
		t.Fatalf("BaseToolWithState 执行不符: %q %v", got, err)
	}
}

func newSendFileFixture(t *testing.T) (*common.MessageBus, *SendFileTool, string) {
	t.Helper()
	bus := common.NewMessageBus(8)
	t.Cleanup(func() { bus.Close() })
	root := t.TempDir()
	hostTmp := filepath.Join(root, "tmp")
	if err := os.MkdirAll(hostTmp, 0755); err != nil {
		t.Fatalf("创建 tmp 目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hostTmp, "a.png"), []byte("x"), 0644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	mapper := files.NewPathMapper(&files.PathMapConfig{Mappings: []files.PathMapping{
		{Host: filepath.Join(root, "workspace"), Container: "/workspace"},
		{Host: hostTmp, Container: "/tmp"},
	}})
	return bus, NewSendFileTool(bus, mapper), hostTmp
}

func TestSendFileToolSendsViaSyncEvent(t *testing.T) {
	bus, tool, hostTmp := newSendFileFixture(t)
	var sent []*messages.Event
	if err := bus.RegisterSyncEventHandler("wxcom", func(_ context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
		if tp != messages.SyncEventTypeSendFile {
			t.Fatalf("同步事件类型不符: %s", tp)
		}
		sent = append(sent, event)
		return &messages.InputMessage{Content: "✅ 文件已成功发送"}, nil
	}); err != nil {
		t.Fatalf("注册 sync handler 失败: %v", err)
	}

	state := &common.AgentMessage{
		SessionID: "s-1",
		Input: &messages.InputMessage{
			Sender: &messages.Sender{Session: "s-1", Channel: "wxcom", ChatID: "chat-1", SenderID: "u1"},
		},
	}
	got, err := tool.Execute(context.Background(), state, map[string]any{"file_path": "/tmp/a.png", "caption": "看图"})
	if err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if got != "✅ 文件已成功发送" {
		t.Fatalf("返回文本不符: %q", got)
	}
	if len(sent) != 1 {
		t.Fatalf("应发送一次，实际 %d", len(sent))
	}
	media := sent[0].Message.Media
	if len(media) != 1 || media[0].URL != filepath.Join(hostTmp, "a.png") ||
		media[0].Type != messages.MediaTypeImage || media[0].Metadata.GetString("caption") != "看图" {
		t.Fatalf("发送事件不符: %+v", media)
	}
}

func TestSendFileToolDelegationSendsToOrigin(t *testing.T) {
	bus, tool, _ := newSendFileFixture(t)
	var channels []string
	handler := func(_ context.Context, _ messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
		channels = append(channels, event.Sender.Channel)
		return &messages.InputMessage{Content: "ok"}, nil
	}
	_ = bus.RegisterSyncEventHandler("ws", handler)
	_ = bus.RegisterSyncEventHandler("wxcom", handler)

	state := &common.AgentMessage{
		SessionID: "s-1",
		Input: &messages.InputMessage{
			Sender: &messages.Sender{Session: "s-1", Channel: "ws", ChatID: "chat-1", SenderID: "u1"},
			Delegation: &messages.DelegationContext{
				Origin: &messages.DelegationOrigin{Channel: "wxcom", ChatID: "chat-2", SenderID: "u2"},
			},
		},
	}
	if _, err := tool.Execute(context.Background(), state, map[string]any{"file_path": "/tmp/a.png"}); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if len(channels) != 2 || channels[0] != "ws" || channels[1] != "wxcom" {
		t.Fatalf("委派任务应先观测再投来源渠道: %v", channels)
	}
}

func TestSendFileToolRejectsMissingFile(t *testing.T) {
	_, tool, _ := newSendFileFixture(t)
	state := &common.AgentMessage{Input: &messages.InputMessage{
		Sender: &messages.Sender{Channel: "wxcom", ChatID: "c", SenderID: "u"},
	}}
	if _, err := tool.Execute(context.Background(), state, map[string]any{"file_path": "/tmp/missing.png"}); err == nil {
		t.Fatal("文件不存在时应报错")
	}
	if _, err := tool.Execute(context.Background(), state, map[string]any{}); err == nil {
		t.Fatal("缺少 file_path 时应报错")
	}
}
