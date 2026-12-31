package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

func TestManagerPromptPublishesEventsAndFinished(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		ev := state.BuildEvent()
		ev.Type = messages.EventMessageDelta
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "你"}
		state.EventHandler(ev)
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	msg := newTestInput("req-1", "s-1", "你好")
	if err := bus.PushInptMessage(context.Background(), msg); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	delta := nextEvent(t, events)
	if delta.Type != messages.EventMessageDelta || delta.ChunkIndex != 1 ||
		delta.ReqID != "req-1" || delta.Sender == nil || delta.Sender.Session != "s-1" {
		t.Fatalf("消息事件不符: %+v", delta)
	}
	finished := nextEvent(t, events)
	if finished.Type != messages.EventFinished || finished.ChunkIndex != 2 {
		t.Fatalf("完成事件不符: %+v", finished)
	}
	state := <-agent.prompted
	if state.Input.AgentName != "codex" {
		t.Fatalf("应回填解析后的 agent 名，实际 %q", state.Input.AgentName)
	}
	waitFor(t, func() bool { return !mgr.IsSessionRunning("s-1") })
}

type fakeUnknownProvider struct {
	ExtensionFuncs
	state     *common.AgentMessage
	turnID    string
	runTurnID string
	calls     int
}

func (p *fakeUnknownProvider) ResolveUnknownTurnState(turnID, runTurnID string) *common.AgentMessage {
	p.turnID = turnID
	p.runTurnID = runTurnID
	p.calls++
	return p.state
}

func TestManagerWiresUnknownTurnResolverAndTracksAgent(t *testing.T) {
	bus := common.NewMessageBus(16)
	defer bus.Close()

	state := common.NewAgentMessage(newTestInput("req-old", "s-1", "旧问题"))
	provider := &fakeUnknownProvider{state: state}
	agent := newFakeAgent("review")

	mgr := NewManager(bus, WithExtension(provider))
	mgr.RegisterAgent(agent, false)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	got := agent.resolveUnknownTurnState("turn-old", "run-old")
	if got != state {
		t.Fatal("未知 turn 状态应由扩展提供")
	}
	if provider.calls != 1 || provider.turnID != "turn-old" || provider.runTurnID != "run-old" {
		t.Fatalf("解析器入参不符: calls=%d turnID=%q runTurnID=%q",
			provider.calls, provider.turnID, provider.runTurnID)
	}
	if state.Input.AgentName != "review" {
		t.Fatalf("应回填 agent 名，实际 %q", state.Input.AgentName)
	}
	if routed := mgr.agentForSession("s-1"); routed != agent {
		t.Fatal("未知 turn 应按发起它的 agent 路由控制请求")
	}

	sub := subscribeEvents(t, bus)
	state.EventHandler(&messages.Event{
		Type:    messages.EventMessageDelta,
		Message: &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "迟到"},
	})
	ev := nextEvent(t, sub)
	if ev.Type != messages.EventMessageDelta || ev.ChunkIndex != 1 {
		t.Fatalf("未知 turn 事件应走统一发布链路: %+v", ev)
	}
}

func TestManagerRoutesAgentByNameAndFallsBackToDefault(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	defaultAgent := newFakeAgent("codex")
	otherAgent := newFakeAgent("review")

	mgr := NewManager(bus)
	mgr.RegisterAgent(defaultAgent, true)
	mgr.RegisterAgent(otherAgent, false)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	msg := newTestInput("req-1", "s-1", "评审")
	msg.AgentName = "review"
	_ = bus.PushInptMessage(context.Background(), msg)
	select {
	case state := <-otherAgent.prompted:
		if state.ReqID != "req-1" {
			t.Fatalf("路由到 review 的消息不符: %+v", state)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("review agent 未收到消息")
	}

	msg2 := newTestInput("req-2", "s-2", "默认")
	msg2.AgentName = "not-exist"
	_ = bus.PushInptMessage(context.Background(), msg2)
	select {
	case state := <-defaultAgent.prompted:
		if state.ReqID != "req-2" || state.Input.AgentName != "codex" {
			t.Fatalf("未知 agent 应回退默认 agent: %+v", state.Input)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("默认 agent 未收到消息")
	}
}

func TestManagerSerialPerSessionAndConcurrentAcrossSessions(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	started := make(chan string, 4)
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer release()
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		started <- state.ReqID
		if state.ReqID == "req-1" {
			<-releaseFirst
		}
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "第一条"))
	select {
	case got := <-started:
		if got != "req-1" {
			t.Fatalf("首条消息不符: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("首条消息未开始")
	}

	// 同会话第二条：应排队并发出排队提示
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-2", "s-1", "第二条"))
	busy := nextEvent(t, events)
	if busy.EventID != "busy_req-2" || busy.Type != messages.EventError || busy.Terminal ||
		!strings.Contains(busy.Message.Content, "队列") {
		t.Fatalf("排队提示不符: %+v", busy)
	}

	// 不同会话可以并发启动
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-3", "s-2", "第三条"))
	select {
	case got := <-started:
		if got != "req-3" {
			t.Fatalf("不同会话应并发启动，实际 %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("不同会话未并发处理")
	}

	// 释放第一条后，同会话第二条才按序执行
	release()
	select {
	case got := <-started:
		if got != "req-2" {
			t.Fatalf("同会话应按序执行第二条，实际 %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("第二条未执行")
	}
}

func TestManagerExtensionWindows(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.Input.Content != "历史\n你好" {
			return errors.New("BeforePrompt 未修改输入: " + state.Input.Content)
		}
		ev := state.BuildEvent()
		ev.Type = messages.EventMessageDelta
		ev.EventID = "item-1"
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "你"}
		state.EventHandler(ev)
		return nil
	}

	var supplementCount int
	var afterErr error
	ext := &recordingExtension{
		handleInputFn: func(_ context.Context, msg *messages.InputMessage) bool {
			return msg.Content == "skip"
		},
		beforePromptFn: func(_ context.Context, state *common.AgentMessage, _ common.IAgent) error {
			state.Input.Metadata.SetThreadID("th-1")
			state.Input.Content = "历史\n" + state.Input.Content
			return nil
		},
		supplementFn: func(_ context.Context, _ *common.AgentMessage, _ common.IAgent, event *messages.Event) {
			supplementCount++
			if event.EventID != "" {
				event.EventID = "ext-" + event.EventID
			}
		},
		afterPromptFn: func(_ context.Context, state *common.AgentMessage, _ common.IAgent, err error) {
			afterErr = err
			// 收尾窗口补发一个事件
			extra := state.BuildEvent()
			extra.Type = messages.EventMessageCompleted
			extra.Message = &messages.Message{Role: messages.RoleAssistant, Content: "补充"}
			state.EventHandler(extra)
		},
	}

	mgr := NewManager(bus, WithExtension(ext))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	// HandleInput 消费的消息不进入 agent
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-skip", "s-skip", "skip"))
	select {
	case state := <-agent.prompted:
		t.Fatalf("被 HandleInput 消费的消息不应进入 agent: %+v", state)
	case <-time.After(100 * time.Millisecond):
	}

	msg := newTestInput("req-1", "s-1", "你好")
	_ = bus.PushInptMessage(context.Background(), msg)

	delta := nextEvent(t, events)
	if delta.Type != messages.EventMessageDelta || delta.EventID != "ext-item-1" || delta.ChunkIndex != 1 {
		t.Fatalf("事件补充未生效: %+v", delta)
	}
	extra := nextEvent(t, events)
	if extra.Type != messages.EventMessageCompleted || extra.Message.Content != "补充" || extra.ChunkIndex != 2 {
		t.Fatalf("AfterPrompt 补发事件不符: %+v", extra)
	}
	finished := nextEvent(t, events)
	if finished.Type != messages.EventFinished || finished.ChunkIndex != 3 {
		t.Fatalf("完成事件不符: %+v", finished)
	}
	if afterErr != nil {
		t.Fatalf("AfterPrompt 应收到 nil 错误，实际 %v", afterErr)
	}
	if msg.ThreadID() != "th-1" {
		t.Fatalf("BeforePrompt 设置的 thread 未生效: %q", msg.ThreadID())
	}
	if supplementCount != 3 {
		t.Fatalf("事件补充次数不符: %d", supplementCount)
	}
	calls := ext.recorded()
	wantPrefix := []string{"HandleInput", "HandleInput", "BeforePrompt", "SupplementEvent", "AfterPrompt"}
	if len(calls) < len(wantPrefix) {
		t.Fatalf("扩展窗口调用顺序不符: %v", calls)
	}
	for i, want := range wantPrefix {
		if calls[i] != want {
			t.Fatalf("扩展窗口调用顺序不符: got %v want 前缀 %v", calls, wantPrefix)
		}
	}
}

func TestManagerBeforePromptErrorPublishesErrorEvent(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	ext := &recordingExtension{
		beforePromptFn: func(context.Context, *common.AgentMessage, common.IAgent) error {
			return errors.New("历史读取失败")
		},
	}
	mgr := NewManager(bus, WithExtension(ext))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好"))
	ev := nextEvent(t, events)
	if ev.Type != messages.EventError || !ev.Terminal || !strings.Contains(ev.Message.Content, "历史读取失败") {
		t.Fatalf("应下发 terminal 错误事件: %+v", ev)
	}
	select {
	case state := <-agent.prompted:
		t.Fatalf("BeforePrompt 失败时不应调用 Prompt: %+v", state)
	default:
	}
}

func TestManagerCancelApproveAnswerAndSteer(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	agent.promptFn = func(_ context.Context, _ *common.AgentMessage) error {
		close(started)
		<-release
		return nil
	}

	var cancelledState *common.AgentMessage
	ext := &recordingExtension{
		onCancelFn: func(_ context.Context, state *common.AgentMessage, _ common.IAgent) {
			cancelledState = state
		},
	}
	mgr := NewManager(bus, WithExtension(ext))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未开始")
	}

	if err := mgr.Steer(context.Background(), common.NewAgentMessage(newTestInput("steer-1", "s-1", "补充"))); err != nil {
		t.Fatalf("Steer 失败: %v", err)
	}
	if err := mgr.Approve("s-1", 77, messages.ApprovalAccept); err != nil {
		t.Fatalf("Approve 失败: %v", err)
	}
	if err := mgr.AnswerUserInput("s-1", 88, map[string][]string{"q1": {"是"}}); err != nil {
		t.Fatalf("AnswerUserInput 失败: %v", err)
	}

	agent.mu.Lock()
	steered := append([]*common.AgentMessage(nil), agent.steered...)
	approves := append([]approvalCall(nil), agent.approved...)
	answers := append([]answerCall(nil), agent.answered...)
	agent.mu.Unlock()
	if len(steered) != 1 || steered[0].Input.Content != "补充" {
		t.Fatalf("Steer 未路由到运行中的 agent: %v", steered)
	}
	if len(approves) != 1 || approves[0].id != 77 || approves[0].decision != messages.ApprovalAccept {
		t.Fatalf("审批未路由到运行中的 agent: %+v", approves)
	}
	if len(answers) != 1 || answers[0].id != 88 || answers[0].answers["q1"][0] != "是" {
		t.Fatalf("作答未路由到运行中的 agent: %+v", answers)
	}

	// /steer 命令直接注入当前 turn，不进入队列
	_ = bus.PushInptMessage(context.Background(), newTestInput("steer-2", "s-1", "/steer 追加"))
	waitFor(t, func() bool { return agent.steeredCount() == 2 })
	agent.mu.Lock()
	secondSteer := agent.steered[1]
	agent.mu.Unlock()
	if secondSteer.Input.Content != "追加" {
		t.Fatalf("/steer 命令内容不符: %q", secondSteer.Input.Content)
	}

	if !mgr.CancelSession("s-1") {
		t.Fatal("CancelSession 应成功")
	}
	if got := agent.cancelledSessions(); len(got) != 1 || got[0] != "s-1" {
		t.Fatalf("取消未路由到 agent: %v", got)
	}
	if cancelledState == nil || cancelledState.ReqID != "req-1" {
		t.Fatalf("OnCancel 窗口未收到运行中轮次: %+v", cancelledState)
	}

	releaseFn()
	ev := nextEvent(t, events)
	if ev.Type != messages.EventFinished {
		t.Fatalf("取消后应正常收尾: %+v", ev)
	}
}

func TestManagerStopWaitsForActiveTurn(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	agent.promptFn = func(_ context.Context, _ *common.AgentMessage) error {
		close(started)
		<-release
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未开始")
	}

	done := make(chan error, 1)
	go func() { done <- mgr.Stop() }()
	select {
	case err := <-done:
		t.Fatalf("活跃 turn 未结束时 Stop 不应返回: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	releaseFn()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stop 应正常返回: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop 未及时返回")
	}
	agent.mu.Lock()
	stopped := agent.stopped
	agent.mu.Unlock()
	if !stopped {
		t.Fatal("Stop 应停止所有 agent")
	}
}

func TestManagerAgentRegistryAndSkills(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()

	agent := newFakeAgent("codex")
	agent.skills = []messages.Skill{{Name: "order", Path: "/skills/order/SKILL.md", Enabled: true}}
	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)

	if got, ok := mgr.GetAgent("codex"); !ok || got != agent {
		t.Fatalf("GetAgent 不符: %v %v", got, ok)
	}
	if mgr.DefaultAgent() != agent {
		t.Fatal("DefaultAgent 不符")
	}
	if ids := mgr.ListAgents(); len(ids) != 1 || ids[0] != "codex" {
		t.Fatalf("ListAgents 不符: %v", ids)
	}
	skills, err := mgr.AgentSkills(context.Background(), "codex")
	if err != nil || len(skills) != 1 || skills[0].Name != "order" {
		t.Fatalf("AgentSkills 不符: %v %v", skills, err)
	}
	if _, err := mgr.AgentSkills(context.Background(), "missing"); err == nil {
		t.Fatal("未知 agent 应报错")
	}
}

func TestManagerSessionStatus(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.ReqID == "req-1" {
			close(started)
			<-release
		}
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "第一条"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未开始")
	}
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-2", "s-1", "第二条"))

	waitFor(t, func() bool {
		status := mgr.SessionStatus("s-1")
		return status.Running && status.ReqID == "req-1" && status.Pending == 1 && status.Busy()
	})
	releaseFn()
	waitFor(t, func() bool { return !mgr.SessionStatus("s-1").Busy() })
}

// Manager 在 Prompt 前把入站媒体转为容器路径，在事件发布前把出站媒体转回宿主机路径。
func TestManagerMapsMediaPaths(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	root := t.TempDir()
	hostTmp := filepath.Join(root, "tmp")
	uploads := filepath.Join(root, "uploads")
	if err := os.MkdirAll(uploads, 0755); err != nil {
		t.Fatalf("创建上传目录失败: %v", err)
	}
	inFile := filepath.Join(uploads, "a.png")
	if err := os.WriteFile(inFile, []byte("x"), 0644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}

	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if len(state.Input.Media) != 1 || state.Input.Media[0].URL != "/tmp/a.png" {
			return errors.New("入站媒体未转换为容器路径")
		}
		ev := state.BuildEvent()
		ev.Type = messages.EventMessageCompleted
		ev.Message = &messages.Message{
			Role:  messages.RoleAssistant,
			Media: []messages.Media{{Type: messages.MediaTypeImage, URL: "/tmp/out.png"}},
		}
		state.EventHandler(ev)
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	mgr.SetPathMapper("codex", files.NewPathMapper(&files.PathMapConfig{Mappings: []files.PathMapping{
		{Host: filepath.Join(root, "workspace"), Container: "/workspace"},
		{Host: hostTmp, Container: "/tmp"},
	}}))
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	msg := newTestInput("req-1", "s-1", "看图")
	msg.Media = []messages.Media{{Type: messages.MediaTypeImage, URL: inFile}}
	if err := bus.PushInptMessage(context.Background(), msg); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	ev := nextEvent(t, events)
	if ev.Type != messages.EventMessageCompleted || ev.Message == nil || len(ev.Message.Media) != 1 ||
		ev.Message.Media[0].URL != filepath.Join(hostTmp, "out.png") {
		t.Fatalf("出站媒体未转换为宿主机路径: %+v", ev)
	}
	if _, err := os.Stat(filepath.Join(hostTmp, "a.png")); err != nil {
		t.Fatalf("入站媒体文件未搬入挂载目录: %v", err)
	}
}

type backgroundTestExtension struct {
	BaseExtension

	mu    sync.Mutex
	calls []string
}

func (e *backgroundTestExtension) record(name string) {
	e.mu.Lock()
	e.calls = append(e.calls, name)
	e.mu.Unlock()
}

func (e *backgroundTestExtension) Start(context.Context) error {
	e.record("start")
	return nil
}

func (e *backgroundTestExtension) BeginStop() { e.record("beginStop") }

func (e *backgroundTestExtension) Wait() { e.record("wait") }

func (e *backgroundTestExtension) recorded() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}

func TestManagerRunsBackgroundExtensionLifecycle(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	ext := &backgroundTestExtension{}
	mgr := NewManager(bus, WithExtension(ext))
	mgr.RegisterAgent(newFakeAgent("codex"), true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if err := mgr.Stop(); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	calls := ext.recorded()
	want := []string{"start", "beginStop", "wait"}
	if len(calls) != len(want) {
		t.Fatalf("后台扩展生命周期调用不符: %v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("后台扩展生命周期调用顺序不符: %v", calls)
		}
	}
}

// 页面事件（<ui_events>）在会话运行中直接 steer 进当前 turn，不新建轮次、不发 busy 提示。
func TestManagerSteersUIEventIntoRunningTurn(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.ReqID == "req-1" {
			close(started)
			<-release
		}
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	uiContent := `<ui_events>{"v":1,"events":[{"ts":1,"view":"V1","event":"selection.change"}]}</ui_events>`
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未开始")
	}

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-ui", "s-1", uiContent))
	waitFor(t, func() bool { return agent.steeredCount() == 1 })
	agent.mu.Lock()
	steered := agent.steered[0]
	agent.mu.Unlock()
	if steered.Input.Content != uiContent {
		t.Fatalf("UI 事件应原样注入当前 turn: %q", steered.Input.Content)
	}
	if status := mgr.SessionStatus("s-1"); status.Pending != 0 {
		t.Fatalf("steer 成功后不应排队: %+v", status)
	}

	releaseFn()
	if ev := nextEvent(t, events); ev.Type != messages.EventFinished || ev.ReqID != "req-1" {
		t.Fatalf("UI 事件不应产生 busy 提示或新轮次: %+v", ev)
	}
	waitFor(t, func() bool { return !mgr.SessionStatus("s-1").Busy() })
}

// steer 失败时页面事件排队等待，但不发「请求繁忙」提示。
func TestManagerQueuesUIEventWithoutBusyNoticeWhenSteerFails(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	agent.steerErr = errors.New("no running turn")
	prompted := make(chan *common.AgentMessage, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		prompted <- state
		if state.ReqID == "req-1" {
			<-release
		}
		return nil
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	uiContent := `<ui_events>{"v":1,"events":[{"ts":1,"view":"V1","event":"selection.change"}]}</ui_events>`
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好"))
	select {
	case got := <-prompted:
		if got.ReqID != "req-1" {
			t.Fatalf("首个 Prompt 不符: %s", got.ReqID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未开始")
	}

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-ui", "s-1", uiContent))
	waitFor(t, func() bool {
		status := mgr.SessionStatus("s-1")
		return status.Running && status.Pending == 1
	})

	releaseFn()
	if ev := nextEvent(t, events); ev.Type != messages.EventFinished || ev.ReqID != "req-1" {
		t.Fatalf("UI 事件排队不应产生请求繁忙提示: %+v", ev)
	}
	select {
	case got := <-prompted:
		if got.ReqID != "req-ui" || got.Input.Content != uiContent {
			t.Fatalf("排队的 UI 事件应按原内容处理: %+v", got.Input)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排队的 UI 事件未被处理")
	}
	if ev := nextEvent(t, events); ev.Type != messages.EventFinished || ev.ReqID != "req-ui" {
		t.Fatalf("UI 事件轮次应收尾: %+v", ev)
	}
}

// Worker 配置排队上限后，超过上限的消息被拒绝并回终态「请求繁忙」提示。
func TestManagerWorkerLimitsRejectsWithBusyNotice(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.ReqID == "req-1" {
			close(started)
			<-release
		}
		return nil
	}

	mgr := NewManager(bus, WithWorkerLimits(common.WorkerLimits{MaxPendingPerKey: 1}))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	_ = bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "第一条"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未开始")
	}

	// req-2 入队等待：收到非终态的排队提示
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-2", "s-1", "第二条"))
	queued := nextEvent(t, events)
	if queued.Type != messages.EventError || queued.Terminal || queued.Message == nil ||
		!strings.Contains(queued.Message.Content, "已进入队列") {
		t.Fatalf("排队提示不符: %+v", queued)
	}

	// req-3 超过单会话排队上限：拒绝并回终态提示
	_ = bus.PushInptMessage(context.Background(), newTestInput("req-3", "s-1", "第三条"))
	rejected := nextEvent(t, events)
	if rejected.Type != messages.EventError || !rejected.Terminal || rejected.ReqID != "req-3" ||
		rejected.Message == nil || rejected.Message.Content != "请求繁忙,请稍后再试" {
		t.Fatalf("超限拒绝提示不符: %+v", rejected)
	}
	if status := mgr.SessionStatus("s-1"); status.Pending != 1 {
		t.Fatalf("被拒绝的消息不应计入 pending: %+v", status)
	}

	releaseFn()
	if ev := nextEvent(t, events); ev.Type != messages.EventFinished || ev.ReqID != "req-1" {
		t.Fatalf("req-1 应收尾: %+v", ev)
	}
	if ev := nextEvent(t, events); ev.Type != messages.EventFinished || ev.ReqID != "req-2" {
		t.Fatalf("req-2 应收尾: %+v", ev)
	}
	waitFor(t, func() bool { return !mgr.SessionStatus("s-1").Busy() })
}

func TestManagerStartInitializesAgents(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	if got := agent.initCount(); got != 1 {
		t.Fatalf("Start 应初始化 agent 一次，实际 %d", got)
	}
}

func TestManagerStartFailsWhenAgentInitFails(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	agent.initErr = errors.New("boom")
	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "init agent codex") {
		t.Fatalf("agent 初始化失败应阻断 Start: %v", err)
	}
}

func TestManagerTrackSessionTurnRoutesControlToTrackedAgent(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	defaultAgent := newFakeAgent("codex")
	trackedAgent := newFakeAgent("review")
	mgr := NewManager(bus)
	mgr.RegisterAgent(defaultAgent, true)
	mgr.RegisterAgent(trackedAgent, false)

	mgr.TrackSessionTurn("s-1", trackedAgent, "s-1")
	if err := mgr.Approve("s-1", 1, messages.ApprovalAccept); err != nil {
		t.Fatalf("Approve 失败: %v", err)
	}
	if err := mgr.AnswerUserInput("s-1", 2, map[string][]string{"q": {"a"}}); err != nil {
		t.Fatalf("AnswerUserInput 失败: %v", err)
	}
	if err := mgr.Steer(context.Background(), common.NewAgentMessage(newTestInput("steer-1", "s-1", "补充"))); err != nil {
		t.Fatalf("Steer 失败: %v", err)
	}
	if !mgr.CancelSession("s-1") {
		t.Fatal("CancelSession 应成功")
	}

	trackedAgent.mu.Lock()
	approved := len(trackedAgent.approved)
	answered := len(trackedAgent.answered)
	steered := len(trackedAgent.steered)
	trackedAgent.mu.Unlock()
	if approved != 1 || answered != 1 || steered != 1 {
		t.Fatalf("控制输入未路由到登记的 agent: approve=%d answer=%d steer=%d", approved, answered, steered)
	}
	if got := trackedAgent.cancelledSessions(); len(got) != 1 || got[0] != "s-1" {
		t.Fatalf("取消未路由到登记的 agent: %v", got)
	}

	mgr.TrackSessionTurn("s-1", nil, "")
	if err := mgr.Approve("s-1", 3, messages.ApprovalReject); err != nil {
		t.Fatalf("清理后 Approve 失败: %v", err)
	}
	defaultAgent.mu.Lock()
	defaultApproved := len(defaultAgent.approved)
	defaultAgent.mu.Unlock()
	if defaultApproved != 1 {
		t.Fatalf("清理登记后应回退默认 agent，实际审批数 %d", defaultApproved)
	}
}

func TestManagerRawEventsPersistButDoNotPublish(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		raw := state.BuildEvent()
		raw.Metadata.SetValue(messages.MetaDataRawEventMethod, "turn/completed")
		state.EventHandler(raw)
		return nil
	}

	var mu sync.Mutex
	var seen []messages.EventType
	ext := &recordingExtension{
		supplementFn: func(_ context.Context, _ *common.AgentMessage, _ common.IAgent, event *messages.Event) {
			mu.Lock()
			seen = append(seen, event.Type)
			mu.Unlock()
		},
	}
	mgr := NewManager(bus, WithExtension(ext))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	if err := bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好")); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}
	finished := nextEvent(t, events)
	if finished.Type != messages.EventFinished || finished.ChunkIndex != 1 {
		t.Fatalf("内部原始事件不应参与对外编号: %+v", finished)
	}

	mu.Lock()
	got := append([]messages.EventType(nil), seen...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "" || got[1] != messages.EventFinished {
		t.Fatalf("原始事件应走扩展但跳过发布: %v", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if extra, ok := events.Consume(ctx); ok {
		t.Fatalf("内部原始事件不应发布到总线: %+v", extra)
	}
}

type rawEventAgent struct {
	*fakeAgent
	handler common.RawEventHandler
}

func (a *rawEventAgent) SetRawEventHandler(handler common.RawEventHandler) {
	a.handler = handler
}

type rawEventExtension struct {
	BaseExtension

	mu     sync.Mutex
	events []*common.RawEvent
}

func (e *rawEventExtension) RecordRawEvent(event *common.RawEvent) {
	e.mu.Lock()
	e.events = append(e.events, event)
	e.mu.Unlock()
}

func TestManagerWiresRawEventHandler(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()

	rec := &rawEventExtension{}
	mgr := NewManager(bus, WithExtension(rec))
	agent := &rawEventAgent{fakeAgent: newFakeAgent("codex")}
	mgr.RegisterAgent(agent, true)
	if agent.handler == nil {
		t.Fatal("RegisterAgent 应注入 RawEventHandler")
	}

	raw := &common.RawEvent{ThreadID: "th-1", TurnID: "turn-1", RunTurnID: "run-1", Method: string(rpcitem.ItemStarted), RawData: "{}"}
	agent.handler(raw)

	rec.mu.Lock()
	got := append([]*common.RawEvent(nil), rec.events...)
	rec.mu.Unlock()
	if len(got) != 1 || got[0] != raw {
		t.Fatalf("原始事件未转发到扩展: %+v", got)
	}
}

// ownedFakeAgent 在 fakeAgent 上补充归属信息（模拟本机 agent）。
type ownedFakeAgent struct {
	*fakeAgent
	info common.AgentInfo
}

func (a *ownedFakeAgent) Info() common.AgentInfo { return a.info }

func TestManagerListAgentsForFiltersByOwner(t *testing.T) {
	mgr := NewManager(common.NewMessageBus(4))
	mgr.RegisterAgent(newFakeAgent("codex"), true)
	mgr.RegisterAgent(&ownedFakeAgent{
		fakeAgent: newFakeAgent("local:u1:codex"),
		info:      common.AgentInfo{ID: "local:u1:codex", Description: "本机 Codex", Kind: "local", Owner: "u1"},
	}, false)

	u1 := mgr.ListAgentsFor("u1")
	if len(u1) != 2 || u1[0].ID != "codex" || u1[1].ID != "local:u1:codex" {
		t.Fatalf("u1 agents = %+v", u1)
	}
	u2 := mgr.ListAgentsFor("u2")
	if len(u2) != 1 || u2[0].ID != "codex" {
		t.Fatalf("u2 agents = %+v", u2)
	}

	mgr.UnregisterAgent("local:u1:codex")
	if _, ok := mgr.GetAgent("local:u1:codex"); ok {
		t.Fatal("UnregisterAgent 后仍能取到 agent")
	}
	if got := mgr.ListAgentsFor("u1"); len(got) != 1 {
		t.Fatalf("注销后 u1 agents = %+v", got)
	}
}

func TestManagerResolveAgentUsesUserDefaultAndRejectsOtherOwner(t *testing.T) {
	bus := common.NewMessageBus(16)
	defer bus.Close()
	events := subscribeEvents(t, bus)

	shared := newFakeAgent("codex")
	local := &ownedFakeAgent{
		fakeAgent: newFakeAgent("local:u1:codex"),
		info:      common.AgentInfo{ID: "local:u1:codex", Kind: "local", Owner: "u1"},
	}
	for _, agent := range []*fakeAgent{shared, local.fakeAgent} {
		agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
			ev := state.BuildEvent()
			ev.Type = messages.EventFinished
			state.EventHandler(ev)
			return nil
		}
	}

	mgr := NewManager(bus)
	mgr.RegisterAgent(shared, true)
	mgr.RegisterAgent(local, false)
	mgr.SetUserDefaultAgentResolver(func(userID string) string {
		if userID == "u1" {
			return "local:u1:codex"
		}
		return ""
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop()

	// u1 未指定 agent：走本机默认
	input := newTestInput("req-1", "s-1", "你好")
	input.Sender.SenderID = "u1"
	if err := bus.PushInptMessage(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	_ = nextEvent(t, events)
	state := <-local.prompted
	if state.Input.AgentName != "local:u1:codex" {
		t.Fatalf("u1 应使用本机默认 agent，实际 %q", state.Input.AgentName)
	}
	waitFor(t, func() bool { return !mgr.IsSessionRunning("s-1") })

	// u2 显式指定 u1 的本机 agent：越权，回退服务端默认
	input = newTestInput("req-2", "s-2", "你好")
	input.Sender.SenderID = "u2"
	input.AgentName = "local:u1:codex"
	if err := bus.PushInptMessage(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	_ = nextEvent(t, events)
	state = <-shared.prompted
	if state.Input.AgentName != "codex" {
		t.Fatalf("越权选择应回退默认 agent，实际 %q", state.Input.AgentName)
	}
	waitFor(t, func() bool { return !mgr.IsSessionRunning("s-2") })
}

func TestManagerSlowInputHandlingDoesNotBlockOtherSessions(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	prompted := make(chan string, 4)
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		prompted <- state.SessionID
		return nil
	}

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	ext := &recordingExtension{
		handleInputFn: func(_ context.Context, msg *messages.InputMessage) bool {
			if msg.Sender.SessionID() != "s-1" {
				return false
			}
			entered <- struct{}{}
			<-release
			return true
		},
	}

	mgr := NewManager(bus, WithExtension(ext))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	// 先解阻塞再 Stop：Stop 会等待进行中的入站处理返回
	defer mgr.Stop()
	defer unblock()

	if err := bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "委派")); err != nil {
		t.Fatalf("投递消息失败: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("扩展入站窗口未开始")
	}

	// s-1 卡在入站处理里，s-2 的新消息必须照常进入 agent
	if err := bus.PushInptMessage(context.Background(), newTestInput("req-2", "s-2", "另一用户")); err != nil {
		t.Fatalf("投递消息失败: %v", err)
	}
	select {
	case got := <-prompted:
		if got != "s-2" {
			t.Fatalf("应处理 s-2，实际 %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("慢入站处理阻塞了其他会话")
	}
}

func TestManagerCancelThreadInterruptsOnlyMatchingThread(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.ReqID == "req-a1" {
			close(startedA)
			<-releaseA
		}
		return nil
	}
	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	const session = "twin-s"
	_ = bus.PushInptMessage(context.Background(), newDelegatedTestInput("req-a1", session, "A1", "acc-a"))
	select {
	case <-startedA:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 A1 开始执行超时")
	}
	_ = bus.PushInptMessage(context.Background(), newDelegatedTestInput("req-a2", session, "A2", "acc-a"))
	_ = bus.PushInptMessage(context.Background(), newDelegatedTestInput("req-b1", session, "B1", "acc-b"))
	waitFor(t, func() bool { return mgr.SessionStatus(session).Pending == 2 })

	if !mgr.CancelThread(session, delegatedThreadKey(session, "acc-a")) {
		t.Fatal("CancelThread 应命中排队与运行中的同 thread 任务")
	}
	waitFor(t, func() bool { return len(agent.cancelledSessions()) == 1 })
	close(releaseA)
	waitFor(t, func() bool { return !mgr.SessionStatus(session).Busy() })

	var prompted []string
	for {
		select {
		case st := <-agent.prompted:
			prompted = append(prompted, st.ReqID)
			continue
		default:
		}
		break
	}
	if len(prompted) != 2 || prompted[0] != "req-a1" || prompted[1] != "req-b1" {
		t.Fatalf("应只执行 A1 与 B1，实际 %v", prompted)
	}
}

func TestManagerCancelThreadKeepsRunningOtherThread(t *testing.T) {
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := newFakeAgent("codex")
	startedB := make(chan struct{})
	releaseB := make(chan struct{})
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.ReqID == "req-b1" {
			close(startedB)
			<-releaseB
		}
		return nil
	}
	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	const session = "twin-s"
	_ = bus.PushInptMessage(context.Background(), newDelegatedTestInput("req-b1", session, "B1", "acc-b"))
	select {
	case <-startedB:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 B1 开始执行超时")
	}
	_ = bus.PushInptMessage(context.Background(), newDelegatedTestInput("req-a1", session, "A1", "acc-a"))
	waitFor(t, func() bool { return mgr.SessionStatus(session).Pending == 1 })

	if !mgr.CancelThread(session, delegatedThreadKey(session, "acc-a")) {
		t.Fatal("CancelThread 应命中排队的 A1")
	}
	waitFor(t, func() bool { return mgr.SessionStatus(session).Pending == 0 })
	if got := agent.cancelledSessions(); len(got) != 0 {
		t.Fatalf("不应中断其他 thread 的运行 turn: %v", got)
	}
	if !mgr.IsSessionRunning(session) {
		t.Fatal("B1 应仍在运行")
	}
	close(releaseB)
	waitFor(t, func() bool { return !mgr.SessionStatus(session).Busy() })

	var prompted []string
	for {
		select {
		case st := <-agent.prompted:
			prompted = append(prompted, st.ReqID)
			continue
		default:
		}
		break
	}
	if len(prompted) != 1 || prompted[0] != "req-b1" {
		t.Fatalf("应只执行 B1，实际 %v", prompted)
	}
}

func TestManagerCancelThreadHitsTrackedSessionTurn(t *testing.T) {
	bus := common.NewMessageBus(8)
	defer bus.Close()
	agent := newFakeAgent("codex")
	mgr := NewManager(bus)
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	keyA := delegatedThreadKey("s-1", "acc-a")
	keyB := delegatedThreadKey("s-1", "acc-b")
	mgr.TrackSessionTurn("s-1", agent, keyA)

	if mgr.CancelThread("s-1", keyB) {
		t.Fatal("不同 threadKey 不应命中")
	}
	if !mgr.CancelThread("s-1", keyA) {
		t.Fatal("应按登记的 threadKey 命中恢复续跑 turn")
	}
	waitFor(t, func() bool { return len(agent.cancelledSessions()) == 1 })
	mgr.TrackSessionTurn("s-1", nil, "")
	if mgr.CancelThread("s-1", keyA) {
		t.Fatal("清除登记后不应再命中")
	}
}

type fakeThreadObserver struct {
	ExtensionFuncs
	mu      sync.Mutex
	threads []string
}

func (o *fakeThreadObserver) ThreadBound(_ context.Context, _ *common.AgentMessage, _ common.IAgent, threadID string) {
	o.mu.Lock()
	o.threads = append(o.threads, threadID)
	o.mu.Unlock()
}

func TestManagerInjectsThreadHandlerForExtensions(t *testing.T) {
	bus := common.NewMessageBus(16)
	defer bus.Close()

	observer := &fakeThreadObserver{}
	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.ThreadHandler == nil {
			t.Error("ThreadHandler 未注入")
			return nil
		}
		state.ThreadHandler("th-new")
		return nil
	}
	mgr := NewManager(bus, WithExtension(observer))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	if err := bus.PushInptMessage(context.Background(), newTestInput("req-1", "s-1", "你好")); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	waitFor(t, func() bool {
		observer.mu.Lock()
		defer observer.mu.Unlock()
		return len(observer.threads) == 1 && !mgr.IsSessionRunning("s-1")
	})
	observer.mu.Lock()
	got := observer.threads[0]
	observer.mu.Unlock()
	if got != "th-new" {
		t.Fatalf("ThreadBound threadID = %q, want th-new", got)
	}
}
