package channel

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/types"
)

type fakeDelegator struct{}

func (fakeDelegator) Delegate(context.Context, types.DelegationRequest) (*types.DelegationResult, error) {
	return &types.DelegationResult{}, nil
}
func (fakeDelegator) CancelLatest(context.Context, types.ExecutorType, types.DelegationOrigin) (bool, error) {
	return false, nil
}

type delegatorProbeFactory struct {
	got Delegator
}

func (f *delegatorProbeFactory) Type() string { return "delegator-probe" }
func (f *delegatorProbeFactory) CreateFromConfig(_ context.Context, _ *config.ChannelsConfig, common *CommonParams) ([]Channel, error) {
	f.got = common.Delegator
	return []Channel{&MockChannel{name: "delegator-probe", accountID: "default"}}, nil
}

func TestManagerInjectsDelegatorIntoChannelFactories(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	factory := &delegatorProbeFactory{}
	RegisterFactory(factory)
	manager := NewManager(msgBus)
	delegator := fakeDelegator{}
	manager.SetDelegator(delegator)

	if err := manager.InitializeFromConfig(context.Background(), &config.ChannelsConfig{}); err != nil {
		t.Fatalf("初始化通道失败: %v", err)
	}
	if factory.got != delegator {
		t.Fatal("工厂应收到 Manager 注入的 Delegator")
	}
}

type textSenderChannel struct {
	*BaseChannel
	gotChatID string
	gotText   string
}

type switchChannel struct {
	*BaseChannel
	enabled bool
}

func (c *switchChannel) SetDigitalTwinEnabled(enabled bool) {
	c.enabled = enabled
}

func (c *textSenderChannel) SendText(_ context.Context, chatID, content string) error {
	c.gotChatID = chatID
	c.gotText = content
	return nil
}

func TestManagerRoutesDelegatedTextToSourceChannel(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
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
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus)
	target := &switchChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot", BaseChannelConfig{Enabled: true}, msgBus, ""),
		enabled:     true,
	}
	if err := manager.Register(target); err != nil {
		t.Fatalf("注册通道失败: %v", err)
	}
	if err := manager.SetDigitalTwinEnabled("wxcom:work", false); err != nil {
		t.Fatalf("关闭分身失败: %v", err)
	}
	if target.enabled {
		t.Fatal("运行时开关应更新到目标通道")
	}
}
