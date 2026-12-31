package channel_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/channel"
	"github.com/kinwyb/buibuiCodex/internal/channel/base"
	"github.com/kinwyb/buibuiCodex/internal/channel/config"
	_ "github.com/kinwyb/buibuiCodex/internal/channel/wxcom"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeChannel struct {
	name        string
	typeName    base.TypeName
	accountID   string
	sent        chan *messages.Event
	pushed      chan *messages.InputMessage
	texts       chan string
	streams     chan string
	requests    chan messages.SyncEventType
	sendStarted chan struct{}
	blockSend   chan struct{}
}

func newFakeChannel(name string, typeName base.TypeName, accountID string) *fakeChannel {
	return &fakeChannel{
		name:      name,
		typeName:  typeName,
		accountID: accountID,
		sent:      make(chan *messages.Event, 8),
		pushed:    make(chan *messages.InputMessage, 8),
		texts:     make(chan string, 8),
		streams:   make(chan string, 8),
		requests:  make(chan messages.SyncEventType, 8),
	}
}

func (f *fakeChannel) Name() string                    { return f.name }
func (f *fakeChannel) TypeName() base.TypeName         { return f.typeName }
func (f *fakeChannel) AccountID() string               { return f.accountID }
func (f *fakeChannel) Start(ctx context.Context) error { return nil }
func (f *fakeChannel) Stop() error                     { return nil }
func (f *fakeChannel) IsRunning() bool                 { return true }
func (f *fakeChannel) IsAllowed(senderID string) bool  { return true }

func (f *fakeChannel) SendMessage(ctx context.Context, event *messages.Event) error {
	if f.sendStarted != nil {
		f.sendStarted <- struct{}{}
	}
	if f.blockSend != nil {
		<-f.blockSend
	}
	f.sent <- event
	return nil
}

func (f *fakeChannel) HandleEvent(ctx context.Context, event *messages.Event) error {
	return nil
}

func (f *fakeChannel) HandleRequest(ctx context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
	f.requests <- tp
	return &messages.InputMessage{Content: f.name}, nil
}

func (f *fakeChannel) PushInputMessage(ctx context.Context, msg *messages.InputMessage) error {
	f.pushed <- msg
	return nil
}

func (f *fakeChannel) SendText(ctx context.Context, chatID string, content string) error {
	f.texts <- chatID + ":" + content
	return nil
}

func (f *fakeChannel) SendStream(ctx context.Context, reqID, streamID, content string, finish bool) error {
	f.streams <- fmt.Sprintf("%s|%s|%s|%v", reqID, streamID, content, finish)
	return nil
}

func TestInitializeFromConfigCreatesMultiAccountChannels(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	cfg := &channel.ChannelsConfig{
		WxCom: &config.WxComChannelConfig{
			Enabled: true,
			Accounts: map[string]config.WxComAccountConfig{
				"work": {Enabled: true, BotID: "bot_work", Secret: "secret_work"},
				"home": {Enabled: true, BotID: "bot_home", Secret: "secret_home"},
			},
		},
		ThreadBindings: []config.ThreadBindingConfig{{
			SessionKey:    "wxcom:chat-1",
			TargetChannel: "wxcom:home",
			TargetAgent:   "review",
			Priority:      5,
		}},
	}
	if err := m.InitializeFromConfig(context.Background(), cfg); err != nil {
		t.Fatalf("InitializeFromConfig failed: %v", err)
	}
	if m.ChannelCount() != 2 {
		t.Fatalf("ChannelCount = %d, 期望 2", m.ChannelCount())
	}
	work, ok := m.Get("wxcom:work")
	if !ok || work.AccountID() != "bot_work" {
		t.Fatalf("work 账号未按 channel name 注册: ok=%v ch=%+v", ok, work)
	}
	if _, ok := m.Get("wxcom:home"); !ok {
		t.Fatal("home 账号未注册")
	}
	binding, ok := m.GetBindingService().GetBinding("wxcom:chat-1")
	if !ok || binding.TargetChan != "wxcom:home" || binding.AgentName != "review" || binding.Priority != 5 {
		t.Fatalf("会话绑定未按配置应用: ok=%v binding=%+v", ok, binding)
	}
}

func TestDispatchOutboundRoutesByChannelName(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	a := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	b := newFakeChannel("wxcom:b", "wxcom", "bot_b")
	if err := m.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(b); err != nil {
		t.Fatal(err)
	}
	if err := m.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m.StopAll()

	event := &messages.Event{
		Type:       messages.EventMessageDelta,
		ChunkIndex: 1,
		Sender:     &messages.Sender{Channel: "wxcom:b", AccountID: "bot_b", ChatID: "chat"},
		Message:    &messages.Message{IsDetla: true, Content: "hi"},
	}
	if err := bus.PushEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-b.sent:
		if got == nil || got.Message == nil || got.Message.Content != "hi" || got.Sender.Channel != "wxcom:b" {
			t.Fatalf("b 收到的事件不正确: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wxcom:b 未收到出站事件")
	}
	select {
	case got := <-a.sent:
		t.Fatalf("wxcom:a 不应收到发给 b 的事件: %+v", got)
	default:
	}
}

func TestRegisterSyncHandlerUsesChannelName(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	a := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	b := newFakeChannel("wxcom:b", "wxcom", "bot_b")
	if err := m.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(b); err != nil {
		t.Fatal(err)
	}

	event := &messages.Event{Sender: &messages.Sender{Channel: "wxcom:b"}}
	result, err := bus.SyncEvent(context.Background(), messages.SyncEventTypeSendFile, event)
	if err != nil {
		t.Fatalf("SyncEvent failed: %v", err)
	}
	if result == nil || result.Content != "wxcom:b" {
		t.Fatalf("SyncEvent 未路由到 wxcom:b: %+v", result)
	}
}

func TestPushInputMessageRoutesByChannelName(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	a := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	b := newFakeChannel("wxcom:b", "wxcom", "bot_b")
	if err := m.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(b); err != nil {
		t.Fatal(err)
	}

	msg := &messages.InputMessage{Sender: &messages.Sender{Channel: "wxcom:b", ChatID: "chat"}, Content: "hello"}
	if err := m.PushInputMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-b.pushed:
		if got != msg {
			t.Fatalf("b 收到的入站消息不正确: %+v", got)
		}
	default:
		t.Fatal("wxcom:b 未收到入站消息")
	}
	select {
	case got := <-a.pushed:
		t.Fatalf("wxcom:a 不应收到发给 b 的消息: %+v", got)
	default:
	}
}

func TestPushInputMessageBackfillsAccountIDForInternalTrigger(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	cfg := &channel.ChannelsConfig{
		WxCom: &config.WxComChannelConfig{
			Enabled: true,
			Accounts: map[string]config.WxComAccountConfig{
				"work": {Enabled: true, BotID: "bot_work", Secret: "secret_work"},
			},
		},
	}
	if err := m.InitializeFromConfig(context.Background(), cfg); err != nil {
		t.Fatalf("InitializeFromConfig failed: %v", err)
	}

	sub, err := bus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// 内部触发只指定了目标通道，没填账号
	msg := &messages.InputMessage{
		Sender:  &messages.Sender{Channel: "wxcom:work", SenderID: "u1", ChatID: "chat-1"},
		Content: "cron",
	}
	if err := m.PushInputMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, ok := sub.Consume(ctx)
	if !ok || got == nil {
		t.Fatal("未收到内部触发的入站消息")
	}
	if got.Sender.Channel != "wxcom:work" || got.Sender.AccountID != "bot_work" {
		t.Fatalf("Sender 来源信息未回填: %+v", got.Sender)
	}
	if got.Delegation != nil {
		t.Fatalf("数字分身未启用时不应携带 Delegation: %+v", got.Delegation)
	}
}

func TestManagerStopAllStopsDispatch(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	ch := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	if err := m.Register(ch); err != nil {
		t.Fatal(err)
	}
	if err := m.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}

	event := func() *messages.Event {
		return &messages.Event{
			Type:    messages.EventMessageDelta,
			Sender:  &messages.Sender{Channel: "wxcom:a", AccountID: "bot_a", ChatID: "chat"},
			Message: &messages.Message{IsDetla: true, Content: "hi"},
		}
	}

	if err := bus.PushEvent(context.Background(), event()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch.sent:
	case <-time.After(2 * time.Second):
		t.Fatal("StartAll 后未收到出站事件")
	}

	if err := m.StopAll(); err != nil {
		t.Fatal(err)
	}

	// StopAll 关闭订阅后，分发协程退出，后续事件不再投递
	if err := bus.PushEvent(context.Background(), event()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ch.sent:
		t.Fatalf("StopAll 后仍收到出站事件: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}

	// 再次 StartAll 能重新启动分发
	if err := m.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := bus.PushEvent(context.Background(), event()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch.sent:
	case <-time.After(2 * time.Second):
		t.Fatal("重新 StartAll 后未收到出站事件")
	}
	if err := m.StopAll(); err != nil {
		t.Fatal(err)
	}
}

func TestManagerSendTextRoutesByChannelName(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	a := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	b := newFakeChannel("wxcom:b", "wxcom", "bot_b")
	if err := m.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(b); err != nil {
		t.Fatal(err)
	}

	if err := m.SendText(context.Background(), "wxcom:b", "chat-1", "hello"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-b.texts:
		if got != "chat-1:hello" {
			t.Fatalf("b 收到的文本不正确: %q", got)
		}
	default:
		t.Fatal("wxcom:b 未收到文本")
	}
	if err := m.SendText(context.Background(), "wxcom:missing", "chat-1", "hello"); err == nil {
		t.Fatal("不存在的通道应返回错误")
	}
}

func TestManagerSendStreamRoutesByChannelName(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	a := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	b := newFakeChannel("wxcom:b", "wxcom", "bot_b")
	if err := m.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(b); err != nil {
		t.Fatal(err)
	}

	if err := m.SendStream(context.Background(), "wxcom:b", "req-1", "req-1_dt", "已转给在线数字分身，正在执行", false); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-b.streams:
		if got != "req-1|req-1_dt|已转给在线数字分身，正在执行|false" {
			t.Fatalf("b 收到的流式消息不正确: %q", got)
		}
	default:
		t.Fatal("wxcom:b 未收到流式消息")
	}
	if err := m.SendStream(context.Background(), "wxcom:missing", "req-1", "req-1_dt", "x", true); err == nil {
		t.Fatal("不存在的通道应返回错误")
	}
}

func TestDispatchOutboundUsesThreadBinding(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	a := newFakeChannel("wxcom:a", "wxcom", "bot_a")
	b := newFakeChannel("wxcom:b", "wxcom", "bot_b")
	if err := m.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(b); err != nil {
		t.Fatal(err)
	}
	if err := m.BindSession("wxcom:a:chat-1", "wxcom:b"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m.StopAll()

	// 来源是 a，但会话绑定了 b：出站消息应路由到 b
	bound := &messages.Event{
		Type:    messages.EventMessageDelta,
		Sender:  &messages.Sender{Channel: "wxcom:a", AccountID: "bot_a", ChatID: "chat-1"},
		Message: &messages.Message{IsDetla: true, Content: "bound"},
	}
	if err := bus.PushEvent(context.Background(), bound); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-b.sent:
		if got.Message.Content != "bound" {
			t.Fatalf("b 收到的事件不正确: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("绑定会话的出站消息未路由到 wxcom:b")
	}
	select {
	case got := <-a.sent:
		t.Fatalf("wxcom:a 不应收到已绑定到 b 的消息: %+v", got)
	default:
	}

	// 未绑定的会话仍走来源通道 a
	unbound := &messages.Event{
		Type:    messages.EventMessageDelta,
		Sender:  &messages.Sender{Channel: "wxcom:a", AccountID: "bot_a", ChatID: "chat-2"},
		Message: &messages.Message{IsDetla: true, Content: "unbound"},
	}
	if err := bus.PushEvent(context.Background(), unbound); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-a.sent:
		if got.Message.Content != "unbound" {
			t.Fatalf("a 收到的事件不正确: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未绑定会话的出站消息未走来源通道")
	}
}

type policyFakeChannel struct {
	*fakeChannel
	policy  *messages.DigitalTwinPolicy
	enabled *bool
}

func (p *policyFakeChannel) SetPolicy(policy *messages.DigitalTwinPolicy) {
	p.policy = policy
}

func (p *policyFakeChannel) SetDigitalTwinEnabled(enabled bool) {
	p.enabled = &enabled
}

func TestManagerUpdatesDigitalTwinPolicy(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	ch := &policyFakeChannel{fakeChannel: newFakeChannel("wxcom:work", "wxcom", "bot_work")}
	if err := m.Register(ch); err != nil {
		t.Fatal(err)
	}
	policy := messages.DigitalTwinPolicy{Enabled: true, Mode: messages.DelegationModeAction, AllowedSenders: []string{"u1"}}
	if err := m.ApplyDigitalTwinPolicy("wxcom:work", policy); err != nil {
		t.Fatalf("ApplyDigitalTwinPolicy failed: %v", err)
	}
	if ch.policy == nil || !ch.policy.Enabled || ch.policy.Mode != messages.DelegationModeAction ||
		len(ch.policy.AllowedSenders) != 1 {
		t.Fatalf("策略未应用: %+v", ch.policy)
	}
	if err := m.SetDigitalTwinEnabled("wxcom:work", false); err != nil {
		t.Fatalf("SetDigitalTwinEnabled failed: %v", err)
	}
	if ch.enabled == nil || *ch.enabled {
		t.Fatalf("开关未应用: %v", ch.enabled)
	}

	if err := m.ApplyDigitalTwinPolicy("wxcom:missing", policy); err == nil {
		t.Fatal("不存在的通道应返回错误")
	}
	if err := m.SetDigitalTwinEnabled("wxcom:missing", true); err == nil {
		t.Fatal("不存在的通道应返回错误")
	}

	plain := newFakeChannel("wxcom:plain", "wxcom", "bot_plain")
	if err := m.Register(plain); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyDigitalTwinPolicy("wxcom:plain", policy); err == nil {
		t.Fatal("不支持策略的通道应返回错误")
	}
	if err := m.SetDigitalTwinEnabled("wxcom:plain", true); err == nil {
		t.Fatal("不支持开关的通道应返回错误")
	}
}

func TestDispatchOutboundSlowChannelDoesNotBlockOthers(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	m := channel.NewManager(bus)

	slow := newFakeChannel("wxcom:slow", "wxcom", "bot_slow")
	slow.sendStarted = make(chan struct{}, 1)
	slow.blockSend = make(chan struct{})
	fast := newFakeChannel("wxcom:fast", "wxcom", "bot_fast")
	if err := m.Register(slow); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(fast); err != nil {
		t.Fatal(err)
	}
	if err := m.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	var unblockOnce sync.Once
	unblock := func() { unblockOnce.Do(func() { close(slow.blockSend) }) }
	defer m.StopAll()
	defer unblock()

	slowEvent := &messages.Event{
		Type:    messages.EventMessageDelta,
		Sender:  &messages.Sender{Channel: "wxcom:slow", AccountID: "bot_slow", ChatID: "chat-slow"},
		Message: &messages.Message{IsDetla: true, Content: "slow"},
	}
	if err := bus.PushEvent(context.Background(), slowEvent); err != nil {
		t.Fatal(err)
	}
	select {
	case <-slow.sendStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("慢渠道未开始发送")
	}

	fastEvent := &messages.Event{
		Type:    messages.EventMessageDelta,
		Sender:  &messages.Sender{Channel: "wxcom:fast", AccountID: "bot_fast", ChatID: "chat-fast"},
		Message: &messages.Message{IsDetla: true, Content: "fast"},
	}
	if err := bus.PushEvent(context.Background(), fastEvent); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-fast.sent:
		if got.Message.Content != "fast" {
			t.Fatalf("fast 渠道收到错误事件: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("慢渠道阻塞了其他渠道的发送")
	}
}
