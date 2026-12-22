package channel

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeDelegator struct {
	calls         int
	req           messages.DelegationRequest
	result        *messages.DelegationResult
	err           error
	cancelHandled bool
	cancelOrigin  messages.DelegationOrigin
}

func (f *fakeDelegator) Delegate(_ context.Context, req messages.DelegationRequest) (*messages.DelegationResult, error) {
	f.calls++
	f.req = req
	if f.result == nil && f.err == nil {
		f.result = &messages.DelegationResult{AckText: "已转给在线数字分身"}
	}
	return f.result, f.err
}

func (f *fakeDelegator) CancelLatest(_ context.Context, _ messages.ExecutorType, origin messages.DelegationOrigin) (bool, error) {
	f.cancelOrigin = origin
	return f.cancelHandled, nil
}

type recordingCanceller struct {
	sessions []string
}

func (c *recordingCanceller) Cancel(sessionID string) {
	c.sessions = append(c.sessions, sessionID)
}

type textSenderChannel struct {
	*BaseChannel
	gotChatID string
	gotText   string
}

func (c *textSenderChannel) SendText(_ context.Context, chatID, content string) error {
	c.gotChatID = chatID
	c.gotText = content
	return nil
}

type delegatorProbeFactory struct {
	got         Delegator
	gotApproval ApprovalResolver
}

func (f *delegatorProbeFactory) Type() string { return "delegator-probe" }
func (f *delegatorProbeFactory) CreateFromConfig(_ context.Context, _ *config.ChannelsConfig, common *CommonParams) ([]Channel, error) {
	f.got = common.Delegator
	f.gotApproval = common.ApprovalResolver
	return []Channel{&MockChannel{name: "delegator-probe", accountID: "default"}}, nil
}

type fakeApprovalResolver struct {
	channel    string
	chatID     string
	senderID   string
	approvalID any
	decision   string
}

func (f *fakeApprovalResolver) ResolveUIApproval(channel, chatID, senderID string, approvalID any, decision string) (bool, error) {
	f.channel = channel
	f.chatID = chatID
	f.senderID = senderID
	f.approvalID = approvalID
	f.decision = decision
	return true, nil
}

func TestManagerInjectsDelegatorIntoChannelFactories(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	factory := &delegatorProbeFactory{}
	RegisterFactory(factory)
	manager := NewManager(msgBus)
	delegator := &fakeDelegator{}
	approvals := &fakeApprovalResolver{}
	manager.SetDelegator(delegator)
	manager.SetApprovalResolver(approvals)

	if err := manager.InitializeFromConfig(context.Background(), &config.ChannelsConfig{}); err != nil {
		t.Fatalf("初始化通道失败: %v", err)
	}
	if factory.got != delegator {
		t.Fatal("工厂应收到 Manager 注入的 Delegator")
	}
	if factory.gotApproval != approvals {
		t.Fatal("工厂应收到 Manager 注入的 ApprovalResolver")
	}
}

func TestBaseChannelResolvesUIApprovalWithChannelName(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	resolver := &fakeApprovalResolver{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	source.SetApprovalResolver(resolver)

	handled, err := source.ResolveUIApproval("wx-u1", "wx-u1", "ui-1", "accept")
	if err != nil || !handled {
		t.Fatalf("审批回执应被处理: handled=%v err=%v", handled, err)
	}
	if resolver.channel != "wxcom:work" || resolver.chatID != "wx-u1" ||
		resolver.senderID != "wx-u1" || resolver.approvalID != "ui-1" || resolver.decision != "accept" {
		t.Fatalf("审批回执参数不正确: %+v", resolver)
	}
}

func TestManagerRoutesDelegatedTextToSourceChannel(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus)
	target := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	if err := manager.Register(target); err != nil {
		t.Fatalf("注册通道失败: %v", err)
	}
	if err := manager.SendDelegatedText(context.Background(), "wxcom:work", "wx-u1", "最终结果"); err != nil {
		t.Fatalf("发送委派文本失败: %v", err)
	}
	if target.gotChatID != "wx-u1" || target.gotText != "最终结果" {
		t.Fatalf("委派文本路由不正确: chatID=%q text=%q", target.gotChatID, target.gotText)
	}
}

func TestManagerSwitchesDigitalTwinAtRuntime(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus)
	target := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	target.ConfigureDigitalTwin(&fakeDelegator{}, nil, target, DigitalTwinPolicy{Enabled: true})
	if err := manager.Register(target); err != nil {
		t.Fatalf("注册通道失败: %v", err)
	}
	if err := manager.SetDigitalTwinEnabled("wxcom:work", false); err != nil {
		t.Fatalf("关闭分身失败: %v", err)
	}
	if target.twinEnabled.Load() {
		t.Fatal("运行时开关应关闭数字分身")
	}
}

func TestManagerAppliesDigitalTwinPolicyAtRuntime(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus)
	delegator := &fakeDelegator{}
	target := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	target.ConfigureDigitalTwin(delegator, nil, target, DigitalTwinPolicy{})
	if err := manager.Register(target); err != nil {
		t.Fatalf("注册通道失败: %v", err)
	}
	if err := manager.ApplyDigitalTwinPolicy("wxcom:work", DigitalTwinPolicy{
		Enabled:         true,
		PrivateChatOnly: true,
		UserMap:         map[string]string{"wx-u1": "Emp002"},
	}); err != nil {
		t.Fatalf("应用分身策略失败: %v", err)
	}
	if err := target.PublishInbound(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "wx-u1",
			ChatType: messages.ChatTypeDirect,
		},
		Content: "查询订单",
	}); err != nil {
		t.Fatalf("发布入站消息失败: %v", err)
	}
	if delegator.calls != 1 {
		t.Fatalf("应委派一次，实际 %d", delegator.calls)
	}
	if delegator.req.UserID != "Emp002" {
		t.Fatalf("委派用户映射 = %q, want Emp002", delegator.req.UserID)
	}
}

func TestBaseChannelDelegatesNormalizedMessageWithMedia(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	delegator := &fakeDelegator{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, "codex"),
	}
	source.ConfigureDigitalTwin(delegator, nil, source, DigitalTwinPolicy{
		Enabled:         true,
		Mode:            messages.DelegationModeAction,
		PrivateChatOnly: true,
		AllowedSenders:  []string{"wx-u1"},
		UserMap:         map[string]string{"wx-u1": "Emp001"},
	})
	media := messages.Media{Type: messages.MediaTypeFile, URL: "/tmp/报价.xlsx"}

	err := source.PublishInbound(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "wx-u1",
			ChatType: messages.ChatTypeDirect,
		},
		ID:      "msg-1",
		Content: "分析这个报价",
		Media:   []messages.Media{media},
	})
	if err != nil {
		t.Fatalf("发布入站消息失败: %v", err)
	}
	if delegator.calls != 1 {
		t.Fatalf("应委派一次，实际 %d", delegator.calls)
	}
	if delegator.req.UserID != "Emp001" || delegator.req.Content != "分析这个报价" ||
		delegator.req.Mode != messages.DelegationModeAction {
		t.Fatalf("委派内容不正确: %+v", delegator.req)
	}
	if len(delegator.req.Media) != 1 || delegator.req.Media[0].URL != media.URL {
		t.Fatalf("归一化媒体应随任务委派: %+v", delegator.req.Media)
	}
	if delegator.req.Origin.Channel != "wxcom:work" || delegator.req.Origin.AccountID != "bot-1" ||
		delegator.req.Origin.ChatID != "wx-u1" || delegator.req.Origin.SenderID != "wx-u1" ||
		delegator.req.Origin.MessageID != "msg-1" {
		t.Fatalf("委派来源不正确: %+v", delegator.req.Origin)
	}
	if source.gotChatID != "wx-u1" || source.gotText != "已转给在线数字分身" {
		t.Fatalf("受理提示不正确: chatID=%q text=%q", source.gotChatID, source.gotText)
	}
}

func TestBaseChannelRejectsGroupDigitalTwinMessage(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	delegator := &fakeDelegator{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	source.ConfigureDigitalTwin(delegator, nil, source, DigitalTwinPolicy{Enabled: true, PrivateChatOnly: true})

	err := source.PublishInbound(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "group-1",
			ChatType: messages.ChatTypeGroup,
		},
		Content: "查询订单",
	})
	if err != nil {
		t.Fatalf("发布入站消息失败: %v", err)
	}
	if delegator.calls != 0 {
		t.Fatalf("群聊不应委派，实际 %d", delegator.calls)
	}
	if source.gotText != "数字分身当前仅支持私聊" {
		t.Fatalf("群聊提示不正确: %q", source.gotText)
	}
}

func TestBaseChannelRejectsIneligibleDigitalTwinSender(t *testing.T) {
	tests := []struct {
		name   string
		policy DigitalTwinPolicy
		want   string
	}{
		{
			name: "发送者不在白名单",
			policy: DigitalTwinPolicy{
				Enabled:         true,
				PrivateChatOnly: true,
				AllowedSenders:  []string{"allowed"},
			},
			want: "你当前没有数字分身使用权限",
		},
		{
			name: "身份映射为空",
			policy: DigitalTwinPolicy{
				Enabled:         true,
				PrivateChatOnly: true,
				UserMap:         map[string]string{"wx-u1": "  "},
			},
			want: "未找到你的 Web 账号绑定，请联系管理员",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgBus := common.NewMessageBus(4)
			defer msgBus.Close()
			delegator := &fakeDelegator{}
			source := &textSenderChannel{
				BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
			}
			source.ConfigureDigitalTwin(delegator, nil, source, tt.policy)

			if err := source.PublishInbound(context.Background(), &messages.InputMessage{
				Sender: &messages.Sender{
					SenderID: "wx-u1",
					ChatID:   "wx-u1",
					ChatType: messages.ChatTypeDirect,
				},
				Content: "查询订单",
			}); err != nil {
				t.Fatalf("发布入站消息失败: %v", err)
			}
			if delegator.calls != 0 {
				t.Fatalf("不合法发送者不应委派，实际 %d", delegator.calls)
			}
			if source.gotText != tt.want {
				t.Fatalf("拒绝提示不正确: got %q want %q", source.gotText, tt.want)
			}
		})
	}
}

func TestBaseChannelKeepsChannelEventInNormalFlow(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	delegator := &fakeDelegator{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	source.ConfigureDigitalTwin(delegator, nil, source, DigitalTwinPolicy{Enabled: true})
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatalf("订阅入站消息失败: %v", err)
	}
	defer sub.Close()

	if err := source.PublishInboundEvent(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "wx-u1",
			ChatType: messages.ChatTypeDirect,
		},
		Content: "用户反馈事件",
	}); err != nil {
		t.Fatalf("发布渠道事件失败: %v", err)
	}
	if delegator.calls != 0 {
		t.Fatalf("渠道事件不应委派，实际 %d", delegator.calls)
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	got, ok := sub.Consume(waitCtx)
	waitCancel()
	if !ok {
		t.Fatal("渠道事件应继续进入普通流程")
	}
	if got.Content != "用户反馈事件" {
		t.Fatalf("普通流程收到的事件不正确: %+v", got)
	}
}

func TestBaseChannelStopPrefersActiveDigitalTwinTask(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	delegator := &fakeDelegator{cancelHandled: true}
	canceller := &recordingCanceller{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	source.ConfigureDigitalTwin(delegator, canceller, source, DigitalTwinPolicy{Enabled: true})

	if err := source.PublishInbound(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "wx-u1",
			ChatType: messages.ChatTypeDirect,
		},
		ID:      "stop-1",
		Content: "停止",
	}); err != nil {
		t.Fatalf("发布停止消息失败: %v", err)
	}
	if delegator.cancelOrigin.Channel != "wxcom:work" || delegator.cancelOrigin.ChatID != "wx-u1" {
		t.Fatalf("委派停止来源不正确: %+v", delegator.cancelOrigin)
	}
	if len(canceller.sessions) != 0 {
		t.Fatalf("有委派任务时不应取消普通会话: %v", canceller.sessions)
	}
	if source.gotText != "已停止当前数字分身任务" {
		t.Fatalf("停止提示不正确: %q", source.gotText)
	}
}

func TestBaseChannelStopFallsBackToNormalSession(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	delegator := &fakeDelegator{cancelHandled: false}
	canceller := &recordingCanceller{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	source.ConfigureDigitalTwin(delegator, canceller, source, DigitalTwinPolicy{Enabled: true})
	msg := &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "wx-u1",
			ChatType: messages.ChatTypeDirect,
		},
		Content: "stop",
	}

	if err := source.PublishInbound(context.Background(), msg); err != nil {
		t.Fatalf("发布停止消息失败: %v", err)
	}
	if len(canceller.sessions) != 1 || canceller.sessions[0] != msg.Sender.SessionID() {
		t.Fatalf("应取消普通会话: %v", canceller.sessions)
	}
}

func TestDigitalTwinErrorText(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"delegation disabled", messages.ErrDelegationDisabled, "数字分身未启用"},
		{"identity invalid", messages.ErrIdentityInvalid, "未找到你的 Web 账号绑定，请联系管理员"},
		{"target unavailable", messages.ErrTargetUnavailable, "当前没有在线数字分身，请先登录 Web 系统并开启分身模式"},
		{"mode unsupported", messages.ErrExecutorModeUnsupported, "当前在线数字分身不支持可操作模式，请刷新 Web 系统后重试"},
		{"token unavailable", twinrunner.ErrTokenUnavailable, "数字分身暂时不可用，请稍后再试"},
		{"runner unavailable wrapped", fmt.Errorf("open: %w", twinrunner.ErrRunnerUnavailable), "数字分身启动失败，请稍后再试"},
		{"runner open failed", twinrunner.ErrRunnerOpenFailed, "数字分身启动失败，请稍后再试"},
		{"runner capacity", twinrunner.ErrRunnerCapacityExhausted, "数字分身启动失败，请稍后再试"},
		{"runner ready timeout", twinrunner.ErrRunnerReadyTimeout, "数字分身启动失败，请稍后再试"},
		{"unknown", errors.New("boom"), "数字分身暂时不可用，请稍后再试"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := digitalTwinErrorText(tt.err); got != tt.want {
				t.Fatalf("digitalTwinErrorText(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}
