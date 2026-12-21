package codex

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
)

type ThreadStartOption func(*rpcitem.StartThreadParams)

// NewThreadStartParam 创建一个线程启动参数
func NewThreadStartParam(workspace string, options ...ThreadStartOption) *rpcitem.StartThreadParams {
	ret := &rpcitem.StartThreadParams{
		Workspace: workspace,
	}
	for _, option := range options {
		option(ret)
	}
	return ret
}

// ThreadStartWithSendbox 配置沙盒模式
func ThreadStartWithSendbox(sendbox rpcitem.SandboxMode) ThreadStartOption {
	return func(params *rpcitem.StartThreadParams) {
		params.Sandbox = sendbox
	}
}

// ThreadStartWithConfig 线程默认配置
func ThreadStartWithConfig(config *rpcitem.ThreadConfig) ThreadStartOption {
	return func(params *rpcitem.StartThreadParams) {
		params.Config = config
	}
}

// ThreadStartWithDynamicTool 添加动态函数
func ThreadStartWithDynamicTool(dyts ...rpcitem.DynamicTool) ThreadStartOption {
	return func(params *rpcitem.StartThreadParams) {
		params.DynamicTools = append(params.DynamicTools, dyts...)
	}
}

func ThreadStartWithInstructions(instructions string) ThreadStartOption {
	return func(params *rpcitem.StartThreadParams) {
		params.Instructions = instructions
	}
}

func ThreadStartWithModelProvider(modelProvider string) ThreadStartOption {
	return func(params *rpcitem.StartThreadParams) {
		params.ModelProvider = modelProvider
	}
}

type Thread struct {
	client        *client
	threadID      string
	turnMux       sync.Mutex
	turnSub       map[string]clientEventHandler
	unknowTurnSub clientEventHandler
}

// NewThread 创建Thread
func NewThread(client *client) *Thread {
	return &Thread{
		client:  client,
		turnSub: make(map[string]clientEventHandler),
	}
}

func (t *Thread) ThreadID() string {
	return t.threadID
}

// Start 启动一个线程,返回线程ID
func (t *Thread) Start(ctx context.Context, params rpcitem.StartThreadParams) (string, error) {
	var res rpcitem.StartThreadResult
	err := t.client.Call(ctx, rpcitem.ThreadStart, params, &res)
	if err != nil {
		return "", err
	}
	t.threadID = res.Thread.ID
	t.client.SubScribeEvent(t.threadID, t.eventHandler)
	return res.Thread.ID, nil
}

// Resume 恢复一个线程
func (t *Thread) Resume(ctx context.Context, threadID string) error {
	_, err := t.ResumeWithThread(ctx, threadID)
	return err
}

// ResumeWithThread 恢复线程并返回 app-server 的线程快照。
// 恢复判断必须读取返回的 turn 状态：进程重启后，旧 turn 会在 resume 时
// 从 inProgress 收敛为 interrupted，只有拿到这个状态才能决定是否继续执行。
func (t *Thread) ResumeWithThread(ctx context.Context, threadID string) (*rpcitem.Thread, error) {
	var res rpcitem.StartThreadResult
	err := t.client.Call(ctx, rpcitem.ThreadResume, map[string]string{
		"threadId": threadID,
	}, &res)
	if err != nil {
		return nil, err
	}
	t.threadID = res.Thread.ID
	t.client.SubScribeEvent(t.threadID, t.eventHandler)
	return &res.Thread, nil
}

func (t *Thread) eventHandler(event *clientEvent) {
	t.turnMux.Lock()
	sub, ok := t.turnSub[event.TurnID]
	t.turnMux.Unlock()
	if ok {
		sub(event)
		if event.Method == string(rpcitem.TurnCompleted) {
			t.UnSubScribeEvent(event.TurnID)
		}
		return
	} else if t.unknowTurnSub != nil {
		t.unknowTurnSub(event)
		return
	}
	slog.Debug("turn eventHandler => " + event.Method + " " + event.RawData.String())
}

// SubUnknowTurnEvent 订阅未知的Turn信息,这是因为turn如果中断，后续thread恢复后可能继续执行，而turn整个已经不存在于运行状态中了
func (t *Thread) SubUnknowTurnEvent(handler clientEventHandler) {
	t.unknowTurnSub = handler
}

// SubScribeEvent 订阅事件
func (t *Thread) SubScribeEvent(turnID string, handler clientEventHandler) error {
	if turnID == "" {
		return fmt.Errorf("turn id is empty")
	}
	t.turnMux.Lock()
	defer t.turnMux.Unlock()
	t.turnSub[turnID] = handler
	return nil
}

// UnSubScribeEvent 取消事件订阅
func (t *Thread) UnSubScribeEvent(turnID string) {
	if turnID == "" {
		return
	}
	t.turnMux.Lock()
	defer t.turnMux.Unlock()
	delete(t.turnSub, turnID)
}

// Turn 创建一个turn
func (t *Thread) Turn() (*Turn, error) {
	if t.threadID == "" {
		return nil, errors.New("threadId is empty")
	}
	return NewTurn(t.client, t), nil
}
