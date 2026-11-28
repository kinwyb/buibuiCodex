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
