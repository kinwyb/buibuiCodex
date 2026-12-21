package wxcom

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/channel/base"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeInputPusher struct {
	pushed     []*messages.InputMessage
	syncs      []*messages.InputEvent
	syncResult *messages.InputEventResult
	syncErr    error
}

func (f *fakeInputPusher) PushInptMessage(ctx context.Context, msg *messages.InputMessage) error {
	f.pushed = append(f.pushed, msg)
	return nil
}

func (f *fakeInputPusher) SyncInput(ctx context.Context, event *messages.InputEvent) (*messages.InputEventResult, error) {
	f.syncs = append(f.syncs, event)
	return f.syncResult, f.syncErr
}

func newTestHandler(pusher *fakeInputPusher, allowedIDs []string, defaultAgent string) *wsHandler {
	ch := base.NewBaseChannel("wxcom:work", "test_bot", allowedIDs, defaultAgent, pusher)
	h := newWsHandler(context.Background(), slog.Default(), "wxcom:work", "test_bot", ch)
	h.SetWs(sdk.NewWsManager(&sdk.WxComConfig{}, slog.Default(), h, nil))
	return h
}

func TestIsUIActionApproval(t *testing.T) {
	event := &messages.Event{
		EventID: "ui-1",
		Message: &messages.Message{Content: "删除打样单", Approval: &messages.MessageApproval{Method: "uiActApproval", Reason: "删除打样单「A001」"}},
	}
	if !newTestHandler(&fakeInputPusher{}, nil, "").isUIActionApproval(event) {
		t.Fatal("应识别界面动作审批事件")
	}
	if newTestHandler(&fakeInputPusher{}, nil, "").isUIActionApproval(&messages.Event{Message: &messages.Message{}}) {
		t.Fatal("缺少 Approval 信息时不应识别为界面动作审批")
	}
}

func TestUIActionApprovalCard(t *testing.T) {
	h := newTestHandler(&fakeInputPusher{}, nil, "")
	event := &messages.Event{
		EventID: "ui-1",
		Message: &messages.Message{
			Content:  "删除打样单",
			Approval: &messages.MessageApproval{Method: "uiActApproval", Reason: "删除打样单「A001」"},
		},
	}
	card := h.uiActionApprovalCard(event)
	if card.TaskID != "ui-1" || card.MainTitle == nil || card.MainTitle.Title != "删除打样单" {
		t.Fatalf("审批卡片标题或任务标识不正确: %+v", card)
	}
	if len(card.ButtonList) != 2 || card.ButtonList[0].Key != "accept" || card.ButtonList[1].Key != "decline" {
		t.Fatalf("审批按钮决定值不正确: %+v", card.ButtonList)
	}
}

func TestResolveUIApprovalForwardsSyncInput(t *testing.T) {
	pusher := &fakeInputPusher{
		syncResult: &messages.InputEventResult{ApprovalID: "ui-1", ApprovalRecived: true},
	}
	h := newTestHandler(pusher, nil, "")
	sender := &messages.Sender{Channel: "wxcom:work", AccountID: "test_bot", SenderID: "wx-u1", ChatID: "wx-u1"}

	handled, err := h.resolveUIApproval(sender, "ui-1", "accept")
	if err != nil || !handled {
		t.Fatalf("审批回执处理失败: handled=%v err=%v", handled, err)
	}
	if len(pusher.syncs) != 1 {
		t.Fatalf("应转发一条 SyncInput，实际 %d", len(pusher.syncs))
	}
	syncInput := pusher.syncs[0]
	if syncInput.EventType != messages.InputEventTypeApproval || syncInput.ApprovalID != "ui-1" ||
		!syncInput.ApprovalDecision || syncInput.ApprovalResult != "accept" || syncInput.Sender != sender {
		t.Fatalf("SyncInput 参数不正确: %+v", syncInput)
	}
}

func TestResolveUIApprovalDeclineIsHandled(t *testing.T) {
	pusher := &fakeInputPusher{
		syncResult: &messages.InputEventResult{ApprovalID: "ui-1", ApprovalRecived: true},
	}
	h := newTestHandler(pusher, nil, "")
	sender := &messages.Sender{Channel: "wxcom:work", SenderID: "wx-u1", ChatID: "wx-u1"}

	handled, err := h.resolveUIApproval(sender, "ui-1", "decline")
	if err != nil || !handled {
		t.Fatalf("拒绝回执也应已处理: handled=%v err=%v", handled, err)
	}
	if pusher.syncs[0].ApprovalDecision || pusher.syncs[0].ApprovalResult != "decline" {
		t.Fatalf("SyncInput 参数不正确: %+v", pusher.syncs[0])
	}
}

func TestResolveUIApprovalUnhandledFallsBack(t *testing.T) {
	pusher := &fakeInputPusher{
		syncResult: &messages.InputEventResult{ApprovalID: "ui-1", ApprovalRecived: false},
	}
	h := newTestHandler(pusher, nil, "")
	sender := &messages.Sender{Channel: "wxcom:work", SenderID: "wx-u1", ChatID: "wx-u1"}

	handled, err := h.resolveUIApproval(sender, "ui-1", "accept")
	if handled || err != nil {
		t.Fatalf("未匹配到审批应返回未处理: handled=%v err=%v", handled, err)
	}
}

func TestResolveUIApprovalNoHandlerFallsBack(t *testing.T) {
	pusher := &fakeInputPusher{syncErr: common.SyncInputHandlerNotExist}
	h := newTestHandler(pusher, nil, "")
	sender := &messages.Sender{Channel: "wxcom:work", SenderID: "wx-u1", ChatID: "wx-u1"}

	handled, err := h.resolveUIApproval(sender, "ui-1", "accept")
	if handled || err != nil {
		t.Fatalf("未注册审批层应按未处理走原分支: handled=%v err=%v", handled, err)
	}
}

func TestResolveUIApprovalErrorIsHandledFailure(t *testing.T) {
	pusher := &fakeInputPusher{syncErr: errors.New("审批与来源会话不一致")}
	h := newTestHandler(pusher, nil, "")
	sender := &messages.Sender{Channel: "wxcom:work", SenderID: "wx-u1", ChatID: "wx-u1"}

	handled, err := h.resolveUIApproval(sender, "ui-1", "accept")
	if !handled || err == nil {
		t.Fatalf("匹配到审批但失败时应返回 handled+err: handled=%v err=%v", handled, err)
	}
}

func TestHandleEventDoesNotCarryDelegationPolicy(t *testing.T) {
	pusher := &fakeInputPusher{}
	h := newTestHandler(pusher, nil, "main")
	h.channel.SetPolicy(&messages.DigitalTwinPolicy{Enabled: true, Mode: messages.DelegationModeRead})
	frame := &sdk.WsFrame{
		Headers: map[string]string{"req_id": "event-1"},
		Body: map[string]any{
			"msgtype": "event",
			"from":    map[string]any{"userid": "wx-u1"},
			"chatid":  "wx-u1",
			"event": map[string]any{
				"eventtype": sdk.EventTypeTemplateCardEvent,
				"template_card_event": map[string]any{
					"card_type": "button_interaction",
					"event_key": "open_detail",
					"task_id":   "task-9",
				},
			},
		},
	}

	h.handleEvent(frame)
	if len(pusher.pushed) != 1 {
		t.Fatalf("应发布 1 条模板卡片事件，实际 %d", len(pusher.pushed))
	}
	if pusher.pushed[0].DelegationPolicy != nil {
		t.Fatalf("事件类消息不应携带 DelegationPolicy: %+v", pusher.pushed[0].DelegationPolicy)
	}
}

func TestHandleMessageCarriesDelegationPolicy(t *testing.T) {
	pusher := &fakeInputPusher{}
	h := newTestHandler(pusher, nil, "main")
	h.channel.SetPolicy(&messages.DigitalTwinPolicy{Enabled: true, Mode: messages.DelegationModeRead})
	frame := &sdk.WsFrame{
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":       sdk.MsgTypeText,
			"chattype":      "single",
			"from":          map[string]any{"userid": "u1"},
			sdk.MsgTypeText: map[string]any{"content": "hello"},
		},
	}

	h.handleMessage(frame)
	if len(pusher.pushed) != 1 {
		t.Fatalf("应发布 1 条入站消息，实际 %d", len(pusher.pushed))
	}
	if pusher.pushed[0].DelegationPolicy == nil || !pusher.pushed[0].DelegationPolicy.Enabled {
		t.Fatalf("普通消息应携带 DelegationPolicy: %+v", pusher.pushed[0].DelegationPolicy)
	}
	if pusher.pushed[0].Delegation != nil {
		t.Fatalf("渠道层不应设置 Delegation: %+v", pusher.pushed[0].Delegation)
	}
}

func TestHandleMessageRejectsDisallowedSender(t *testing.T) {
	pusher := &fakeInputPusher{}
	h := newTestHandler(pusher, []string{"allowed"}, "main")
	frame := &sdk.WsFrame{
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":       sdk.MsgTypeText,
			"chattype":      "single",
			"from":          map[string]any{"userid": "intruder"},
			sdk.MsgTypeText: map[string]any{"content": "hello"},
		},
	}

	h.handleMessage(frame)
	if len(pusher.pushed) != 0 {
		t.Fatalf("白名单外用户不应发布到总线: %+v", pusher.pushed)
	}
}

func TestHandleMessagePushesInboundWithDefaultAgent(t *testing.T) {
	pusher := &fakeInputPusher{}
	h := newTestHandler(pusher, []string{"user1"}, "main")
	frame := &sdk.WsFrame{
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":       sdk.MsgTypeText,
			"chattype":      "single",
			"from":          map[string]any{"userid": "user1"},
			sdk.MsgTypeText: map[string]any{"content": "hello"},
		},
	}

	h.handleMessage(frame)
	if len(pusher.pushed) != 1 {
		t.Fatalf("应发布 1 条入站消息，实际 %d", len(pusher.pushed))
	}
	inbound := pusher.pushed[0]
	if inbound.AgentName != "main" {
		t.Fatalf("默认 agent 未写入: %q", inbound.AgentName)
	}
	if inbound.Sender.Channel != "wxcom:work" || inbound.Sender.AccountID != "test_bot" ||
		inbound.Sender.SenderID != "user1" || inbound.Sender.ChatID != "user1" {
		t.Fatalf("Sender 不正确: %+v", inbound.Sender)
	}
}

func TestHandleEventTemplateCardPublishesInbound(t *testing.T) {
	pusher := &fakeInputPusher{}
	h := newTestHandler(pusher, nil, "main")
	frame := &sdk.WsFrame{
		Headers: map[string]string{"req_id": "event-1"},
		Body: map[string]any{
			"msgtype": "event",
			"from":    map[string]any{"userid": "wx-u1"},
			"chatid":  "wx-u1",
			"event": map[string]any{
				"eventtype": sdk.EventTypeTemplateCardEvent,
				"template_card_event": map[string]any{
					"card_type": "button_interaction",
					"event_key": "open_detail",
					"task_id":   "task-9",
				},
			},
		},
	}

	h.handleEvent(frame)
	if len(pusher.pushed) != 1 {
		t.Fatalf("应发布 1 条模板卡片事件，实际 %d", len(pusher.pushed))
	}
	inbound := pusher.pushed[0]
	if inbound.Metadata == nil {
		t.Fatal("缺少 Metadata")
	}
	if inbound.Metadata.GetString("event_type") != sdk.EventTypeTemplateCardEvent ||
		inbound.Metadata.GetString("event_key") != "open_detail" ||
		inbound.Metadata.GetString("event_task") != "task-9" {
		t.Fatalf("事件 Metadata 不正确: %+v", inbound.Metadata)
	}
}
