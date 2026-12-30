package tools

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestScreenshotGroupIsSeparateFromUI(t *testing.T) {
	bridge := NewUIBridge()
	for _, tool := range UIGroup(bridge).Tools {
		if tool.Name() == "screenshot" {
			t.Fatalf("截图不应混进 ui 工具组")
		}
	}
	group := ScreenshotGroup(bridge)
	if group.Namespace != "screenshot" {
		t.Fatalf("截图工具组命名空间应为 screenshot，实际 %q", group.Namespace)
	}
	if len(group.Tools) != 1 || group.Tools[0].Name() != "screenshot" {
		t.Fatalf("截图工具组应只有 screenshot，实际 %+v", group.Tools)
	}
}

func TestUIScreenshotSendsCapturedFileToUser(t *testing.T) {
	transport := &fakeUITransport{resp: &UIResponseData{
		OK:         true,
		Screenshot: &UIScreenshotData{FileID: "f-1", Name: "ui-shot.jpg"},
	}}
	bridge := testUIBridge(transport)
	bridge.SetFileResolver(func(owner, fileID string) (string, string, bool) {
		if owner != "u-1" || fileID != "f-1" {
			return "", "", false
		}
		return "/tmp/ws/ui-shot.jpg", "ui-shot.jpg", true
	})
	bus := common.NewMessageBus(8)
	t.Cleanup(func() { bus.Close() })
	bridge.SetBus(bus)

	var channels []string
	var media messages.Media
	handler := func(_ context.Context, _ messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
		channels = append(channels, event.Sender.Channel)
		media = event.Message.Media[0]
		return &messages.InputMessage{Content: "ok"}, nil
	}
	if err := bus.RegisterSyncEventHandler("ws", handler); err != nil {
		t.Fatalf("注册 ws handler 失败: %v", err)
	}
	if err := bus.RegisterSyncEventHandler("wxcom", handler); err != nil {
		t.Fatalf("注册 wxcom handler 失败: %v", err)
	}

	state := testState("ws_u-1_twin_tab-a")
	state.Input = &messages.InputMessage{
		Sender: &messages.Sender{Channel: "ws", AccountID: "u-1", ChatID: "twin_tab-a"},
		Delegation: &messages.DelegationContext{
			Origin: &messages.DelegationOrigin{Channel: "wxcom", ChatID: "c-1", SenderID: "u-2"},
		},
	}
	content, err := (&UIScreenshotTool{bridge: bridge}).Execute(context.Background(), state, map[string]any{"caption": "当前界面"})
	if err != nil {
		t.Fatalf("截图应成功，实际失败: %v", err)
	}
	if content == "" {
		t.Fatal("应返回给模型的说明文字")
	}
	if transport.req == nil || transport.req.Op != "screenshot" {
		t.Fatalf("应下发 screenshot 请求，实际 %+v", transport.req)
	}
	if len(channels) != 2 || channels[0] != "ws" || channels[1] != "wxcom" {
		t.Fatalf("数字分身应先发 Web 观测台再发来源渠道: %v", channels)
	}
	if media.Type != messages.MediaTypeImage || media.URL != "/tmp/ws/ui-shot.jpg" {
		t.Fatalf("截图媒体不符: %+v", media)
	}
	if caption := media.Metadata.GetString("caption"); caption != "当前界面" {
		t.Fatalf("说明文字应带上，实际 %q", caption)
	}
}

type countingUITransport struct {
	*fakeUITransport
	requests int
}

func (c *countingUITransport) Request(ctx context.Context, sessionID string, req *UIRequestData) (*UIResponseData, error) {
	c.requests++
	return c.fakeUITransport.Request(ctx, sessionID, req)
}

func TestUIScreenshotSendsOncePerTurn(t *testing.T) {
	transport := &countingUITransport{fakeUITransport: &fakeUITransport{resp: &UIResponseData{
		OK:         true,
		Screenshot: &UIScreenshotData{FileID: "f-1", Name: "ui-shot.jpg"},
	}}}
	bridge := testUIBridge(transport)
	bridge.SetFileResolver(func(owner, fileID string) (string, string, bool) {
		return "/tmp/ws/ui-shot.jpg", "ui-shot.jpg", true
	})
	bus := common.NewMessageBus(8)
	t.Cleanup(func() { bus.Close() })
	bridge.SetBus(bus)
	sends := 0
	if err := bus.RegisterSyncEventHandler("ws", func(_ context.Context, _ messages.SyncEventType, _ *messages.Event) (*messages.InputMessage, error) {
		sends++
		return &messages.InputMessage{Content: "ok"}, nil
	}); err != nil {
		t.Fatalf("注册 ws handler 失败: %v", err)
	}

	newState := func() *common.AgentMessage {
		state := testState("ws_u-1_twin_tab-a")
		state.Input = &messages.InputMessage{
			Sender: &messages.Sender{Channel: "ws", AccountID: "u-1", ChatID: "twin_tab-a"},
		}
		return state
	}
	tool := &UIScreenshotTool{bridge: bridge}
	state := newState()
	if _, err := tool.Execute(context.Background(), state, map[string]any{}); err != nil {
		t.Fatalf("首次截图应成功: %v", err)
	}
	// 同一轮再调用两次：不应再请求页面、也不再发送文件
	for i := 0; i < 2; i++ {
		content, err := tool.Execute(context.Background(), state, map[string]any{})
		if err != nil {
			t.Fatalf("重复调用不应报错: %v", err)
		}
		if content != screenshotRepeatText {
			t.Fatalf("重复调用结果 = %q", content)
		}
	}
	if transport.requests != 1 || sends != 1 {
		t.Fatalf("同一轮应只截图并发送一次，请求 %d 次、发送 %d 次", transport.requests, sends)
	}
	// 新的一轮（新的输入）仍能正常截图
	if _, err := tool.Execute(context.Background(), newState(), map[string]any{}); err != nil {
		t.Fatalf("新一轮截图应成功: %v", err)
	}
	if transport.requests != 2 || sends != 2 {
		t.Fatalf("新一轮应再次截图发送，请求 %d 次、发送 %d 次", transport.requests, sends)
	}
}
