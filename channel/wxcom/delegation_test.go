package wxcom

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/kinwyb/buibuiCodex/channel"
	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/types"
)

type fakeWxDelegator struct {
	calls         int
	req           types.DelegationRequest
	result        *types.DelegationResult
	err           error
	cancel        bool
	cancelHandled bool
	cancelOrigin  types.DelegationOrigin
	cancelErr     error
}

func (f *fakeWxDelegator) Delegate(_ context.Context, req types.DelegationRequest) (*types.DelegationResult, error) {
	f.calls++
	f.req = req
	if f.result == nil && f.err == nil {
		f.result = &types.DelegationResult{TaskID: "task-1", SessionID: "ws_Emp001_twin_tab-a"}
	}
	return f.result, f.err
}

func (f *fakeWxDelegator) CancelLatest(_ context.Context, _ types.ExecutorType, origin types.DelegationOrigin) (bool, error) {
	f.cancel = true
	f.cancelOrigin = origin
	return f.cancelHandled, f.cancelErr
}

type fakeWxCanceller struct {
	sessionIDs []string
}

func (f *fakeWxCanceller) Cancel(sessionID string) {
	f.sessionIDs = append(f.sessionIDs, sessionID)
}

func newDelegationTestChannel(cfg *config.WxComDigitalTwinConfig, delegator channel.Delegator) *Channel {
	msgBus := bus.NewMessageBus(4)
	base := channel.NewChannelBase("wxcom:work", "bot-1", channel.BaseChannelConfig{Enabled: true}, msgBus, "codex")
	c := &Channel{
		BaseChannel:  base,
		config:       &WxComConfig{Enabled: true, BotID: "bot-1", Secret: "secret"},
		digitalTwin:  cfg,
		delegator:    delegator,
		defaultAgent: "codex",
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		handler:      NewMessageHandler(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
	c.digitalTwinEnabled.Store(cfg != nil && cfg.Enabled)
	return c
}

func TestWxComDelegatesEligiblePrivateText(t *testing.T) {
	delegator := &fakeWxDelegator{}
	cfg := &config.WxComDigitalTwinConfig{
		Enabled:        true,
		AllowedSenders: []string{"wx-u1"},
		UserMap:        map[string]string{"wx-u1": "Emp001"},
	}
	c := newDelegationTestChannel(cfg, delegator)
	msg := &WsMessage{
		Frame:    &WsFrame{Headers: map[string]string{"req_id": "msg-1"}},
		MsgType:  MsgTypeText,
		ChatType: "single",
		ChatID:   "wx-u1",
		UserID:   "wx-u1",
		Content:  "查询今天的订单",
	}

	if !c.tryDelegate(msg) {
		t.Fatal("合法私聊应被分身接管")
	}
	if delegator.calls != 1 {
		t.Fatalf("一次消息只应委派一次，实际 %d", delegator.calls)
	}
	if delegator.req.UserID != "Emp001" || delegator.req.Content != "查询今天的订单" || delegator.req.Executor != types.ExecutorWeb {
		t.Fatalf("委派请求不正确: %+v", delegator.req)
	}
	if delegator.req.Origin.Channel != "wxcom:work" || delegator.req.Origin.AccountID != "bot-1" ||
		delegator.req.Origin.ChatID != "wx-u1" || delegator.req.Origin.MessageID != "msg-1" {
		t.Fatalf("委派来源不正确: %+v", delegator.req.Origin)
	}
}

func TestWxComKeepsOrdinaryFlowWhenDelegationDisabledOrMedia(t *testing.T) {
	delegator := &fakeWxDelegator{}
	disabled := newDelegationTestChannel(&config.WxComDigitalTwinConfig{Enabled: false}, delegator)
	if disabled.tryDelegate(&WsMessage{
		MsgType: MsgTypeText, ChatType: "single", ChatID: "wx-u1", UserID: "wx-u1", Content: "hi",
	}) {
		t.Fatal("分身关闭时应继续普通流程")
	}

	enabled := newDelegationTestChannel(&config.WxComDigitalTwinConfig{Enabled: true}, delegator)
	if enabled.tryDelegate(&WsMessage{
		MsgType: MsgTypeImage, ChatType: "single", ChatID: "wx-u1", UserID: "wx-u1", MediaURL: "https://example.com/a.png",
	}) {
		t.Fatal("纯媒体消息应继续普通媒体流程")
	}
	if delegator.calls != 0 {
		t.Fatalf("不可委派消息不应调用 delegator，实际 %d", delegator.calls)
	}
}

func TestWxComRejectsIneligibleDelegation(t *testing.T) {
	delegator := &fakeWxDelegator{}
	cfg := &config.WxComDigitalTwinConfig{Enabled: true, AllowedSenders: []string{"allowed"}}
	c := newDelegationTestChannel(cfg, delegator)
	cases := []*WsMessage{
		{MsgType: MsgTypeText, ChatType: "group", ChatID: "group-1", UserID: "allowed", Content: "hi"},
		{MsgType: MsgTypeText, ChatType: "single", ChatID: "wx-u1", UserID: "wx-u1", Content: "hi"},
	}
	for _, msg := range cases {
		if !c.tryDelegate(msg) {
			t.Fatalf("不合法分身消息应被明确处理并拒绝: %+v", msg)
		}
	}
	if delegator.calls != 0 {
		t.Fatalf("群聊或白名单外用户不应调用 delegator，实际 %d", delegator.calls)
	}
}

func TestWxComDelegationFailureDoesNotPublishSecondAttempt(t *testing.T) {
	delegator := &fakeWxDelegator{err: delegation.ErrTargetUnavailable}
	c := newDelegationTestChannel(&config.WxComDigitalTwinConfig{Enabled: true}, delegator)
	if !c.tryDelegate(&WsMessage{
		MsgType: MsgTypeText, ChatType: "single", ChatID: "wx-u1", UserID: "wx-u1", Content: "hi",
	}) {
		t.Fatal("委派失败也已接管该消息，不能回落普通流程")
	}
	if delegator.calls != 1 {
		t.Fatalf("失败时只应尝试一次，实际 %d", delegator.calls)
	}
	if got := digitalTwinErrorText(delegation.ErrTargetUnavailable); got == "" {
		t.Fatal("无在线执行器应生成用户提示")
	}
	if got := digitalTwinErrorText(errors.New("boom")); got == "" {
		t.Fatal("未知错误应生成兜底提示")
	}
}

func TestWxComUserMapEmptyRejectsDelegation(t *testing.T) {
	delegator := &fakeWxDelegator{}
	c := newDelegationTestChannel(&config.WxComDigitalTwinConfig{
		Enabled: true,
		UserMap: map[string]string{"wx-u1": "  "},
	}, delegator)
	if !c.tryDelegate(&WsMessage{
		MsgType: MsgTypeText, ChatType: "single", ChatID: "wx-u1", UserID: "wx-u1", Content: "hi",
	}) {
		t.Fatal("空映射应拒绝而不是继续普通流程")
	}
	if delegator.calls != 0 {
		t.Fatal("空映射不应调用 delegator")
	}
}

func TestWxComStopPrefersActiveDelegatedTask(t *testing.T) {
	delegator := &fakeWxDelegator{cancelHandled: true}
	c := newDelegationTestChannel(&config.WxComDigitalTwinConfig{Enabled: true}, delegator)
	canceller := &fakeWxCanceller{}
	c.canceler = canceller
	frame := &WsFrame{
		Headers: map[string]string{"req_id": "stop-1"},
		Body: map[string]any{
			"msgtype":   MsgTypeText,
			"chattype":  "single",
			"from":      map[string]any{"userid": "wx-u1"},
			MsgTypeText: map[string]any{"content": "停止"},
		},
	}

	c.handleMessage(frame)
	if !delegator.cancel {
		t.Fatal("停止命令应优先查询委派任务")
	}
	if delegator.cancelOrigin.Channel != "wxcom:work" || delegator.cancelOrigin.ChatID != "wx-u1" {
		t.Fatalf("委派停止来源不正确: %+v", delegator.cancelOrigin)
	}
	if len(canceller.sessionIDs) != 0 {
		t.Fatalf("有委派任务时不应取消企业微信普通会话: %v", canceller.sessionIDs)
	}
}

func TestWxComStopFallsBackToNormalSession(t *testing.T) {
	delegator := &fakeWxDelegator{cancelHandled: false}
	c := newDelegationTestChannel(&config.WxComDigitalTwinConfig{Enabled: true}, delegator)
	canceller := &fakeWxCanceller{}
	c.canceler = canceller
	frame := &WsFrame{
		Body: map[string]any{
			"msgtype":   MsgTypeText,
			"chattype":  "single",
			"from":      map[string]any{"userid": "wx-u1"},
			MsgTypeText: map[string]any{"content": "停止"},
		},
	}

	c.handleMessage(frame)
	if len(canceller.sessionIDs) != 1 || canceller.sessionIDs[0] != "wxcom:work_bot-1_wx-u1" {
		t.Fatalf("无委派任务时应回退普通会话取消: %v", canceller.sessionIDs)
	}
}

func TestWxComDigitalTwinCanBeDisabledAtRuntime(t *testing.T) {
	delegator := &fakeWxDelegator{}
	c := newDelegationTestChannel(&config.WxComDigitalTwinConfig{Enabled: true}, delegator)
	msg := &WsMessage{
		MsgType: MsgTypeText, ChatType: "single", ChatID: "wx-u1", UserID: "wx-u1", Content: "查询订单",
	}
	if !c.tryDelegate(msg) {
		t.Fatal("启用时应进入数字分身")
	}
	c.SetDigitalTwinEnabled(false)
	if c.tryDelegate(msg) {
		t.Fatal("运行时关闭后下一条消息不应再进入数字分身")
	}
	if delegator.calls != 1 {
		t.Fatalf("关闭后不应继续委派，实际调用 %d", delegator.calls)
	}
}
