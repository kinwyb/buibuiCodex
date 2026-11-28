package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/codex/jsonRpc"
	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/db"
	"github.com/kinwyb/buibuiCodex/core/types"
)

type terminalErrorAgent struct {
	err error
}

func (a *terminalErrorAgent) AgentID() string { return "terminal-error" }
func (a *terminalErrorAgent) Init() error     { return nil }
func (a *terminalErrorAgent) Skills(context.Context) ([]types.Skill, error) {
	return nil, nil
}
func (a *terminalErrorAgent) Prompt(context.Context, *types.State) error {
	return a.err
}
func (a *terminalErrorAgent) Approve(any, jsonRpc.ApprovalDecision) error    { return nil }
func (a *terminalErrorAgent) AnswerUserInput(any, map[string][]string) error { return nil }
func (a *terminalErrorAgent) Steer(context.Context, *types.State) error      { return nil }
func (a *terminalErrorAgent) Cancel(context.Context, string) error           { return nil }
func (a *terminalErrorAgent) Stop() error                                    { return nil }

func TestBusyNotificationTerminalOnlyWhenRejected(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus, db.NewData(nil))
	sub, err := msgBus.SubscribeEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	queued := &types.InputMessage{ID: "queued", Channel: "ws", ChatID: "c"}
	manager.busyNotification(ctx, queued, true)
	event, ok := sub.Consume(ctx)
	if !ok || event == nil {
		t.Fatal("应收到排队通知")
	}
	if event.Terminal {
		t.Fatal("已排队的通知不应标记为终态")
	}

	rejected := &types.InputMessage{ID: "rejected", Channel: "ws", ChatID: "c"}
	manager.busyNotification(ctx, rejected, false)
	event, ok = sub.Consume(ctx)
	if !ok || event == nil {
		t.Fatal("应收到拒绝通知")
	}
	if !event.Terminal {
		t.Fatal("被拒绝的请求应标记为终态")
	}
}

func TestAgentPromptFinalErrorIsTerminal(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus, db.NewData(nil))
	agent := &terminalErrorAgent{err: errors.New("boom")}
	manager.RegisterAgent(agent.AgentID(), agent, true)
	sub, err := msgBus.SubscribeEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	state := types.NewState(&types.InputMessage{
		ID:      "req-terminal",
		Session: "ws_u1_c1",
		Content: "hello",
	})
	if err := manager.agentDo(ctx, state, agent); err == nil {
		t.Fatal("Prompt 失败应返回错误")
	}
	event, ok := sub.Consume(ctx)
	if !ok || event == nil {
		t.Fatal("应收到最终错误事件")
	}
	if event.Type != types.EventError || !event.Terminal {
		t.Fatalf("最终错误应为终态: %+v", event)
	}
}
