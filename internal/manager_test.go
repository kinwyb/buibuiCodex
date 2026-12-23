package internal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/channel"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// fakeAgent 用函数桩模拟 common.IAgent。
type fakeAgent struct {
	id       string
	promptFn func(ctx context.Context, state *common.AgentMessage) error

	prompted chan *common.AgentMessage
	stopped  bool
}

func newFakeAgent(id string) *fakeAgent {
	return &fakeAgent{id: id, prompted: make(chan *common.AgentMessage, 8)}
}

func (a *fakeAgent) AgentID() string { return a.id }
func (a *fakeAgent) Init() error     { return nil }
func (a *fakeAgent) Skills(context.Context) ([]messages.Skill, error) {
	return nil, nil
}
func (a *fakeAgent) Prompt(ctx context.Context, state *common.AgentMessage) error {
	select {
	case a.prompted <- state:
	default:
	}
	if a.promptFn != nil {
		return a.promptFn(ctx, state)
	}
	return nil
}
func (a *fakeAgent) Approve(any, messages.ApprovalDecision) error      { return nil }
func (a *fakeAgent) AnswerUserInput(any, map[string][]string) error    { return nil }
func (a *fakeAgent) Steer(context.Context, *common.AgentMessage) error { return nil }
func (a *fakeAgent) Cancel(context.Context, string) error              { return nil }
func (a *fakeAgent) Stop() error                                       { a.stopped = true; return nil }
func (a *fakeAgent) SetRawEventHandler(common.RawEventHandler)         {}

// toolRegistrarAgent 记录挂到 agent 上的工具组。
type toolRegistrarAgent struct {
	*fakeAgent
	namespaces []string
	toolNames  map[string][]string
}

func newToolRegistrarAgent(id string) *toolRegistrarAgent {
	return &toolRegistrarAgent{fakeAgent: newFakeAgent(id), toolNames: make(map[string][]string)}
}

func (a *toolRegistrarAgent) RegisterTool(namespace, _ string, ts ...tools.Tool) {
	a.namespaces = append(a.namespaces, namespace)
	for _, tool := range ts {
		a.toolNames[namespace] = append(a.toolNames[namespace], tool.Name())
	}
}

func (a *toolRegistrarAgent) RegisterToolGroup(group *tools.ToolGroup) {
	a.RegisterTool(group.Namespace, group.Desc, group.Tools...)
}

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "manager.db")
	storage, err := db.NewSQLiteStorage(dbPath)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	return New(Options{Storage: storage}), dbPath
}

func TestManagerInitFromConfigRegistersCodexAgents(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	workspace := t.TempDir()
	cfg := &agents.ManagerConfig{
		Workspace:   workspace,
		Provider:    "openai",
		DockerImage: "codex:test",
		Providers: map[string]*common.ProviderConfig{
			"openai": {DefaultModel: "gpt-test"},
		},
		Agents: []*common.AgentConfig{
			{Name: "alpha"},
			{Name: "beta", Model: "gpt-test-mini"},
		},
	}
	if err := m.InitFromConfig(cfg); err != nil {
		t.Fatalf("InitFromConfig 失败: %v", err)
	}

	if got := m.Agents().ListAgents(); len(got) != 2 || !slices.Contains(got, "alpha") || !slices.Contains(got, "beta") {
		t.Fatalf("agent 未全部注册: %v", got)
	}
	if def := m.Agents().DefaultAgent(); def == nil || def.AgentID() != "alpha" {
		t.Fatalf("默认 agent 应为首个 agent: %+v", def)
	}
	mapper := m.PathMapper("alpha")
	if mapper == nil || mapper.IsNoop() {
		t.Fatal("应给 agent 配置路径映射")
	}
	if got := mapper.ToContainer(filepath.Join(workspace, "alpha", "workspace", "a.txt")); got != "/workspace/a.txt" {
		t.Fatalf("workspace 路径映射不符: %q", got)
	}
	if tmpDir, ok := m.AgentTmpDir("alpha"); !ok || tmpDir != filepath.Join(workspace, "alpha", "tmp") {
		t.Fatalf("tmp 目录不符: %q ok=%v", tmpDir, ok)
	}
	for _, dir := range []string{
		filepath.Join(workspace, "alpha", "workspace"),
		filepath.Join(workspace, "alpha", "tmp"),
		filepath.Join(workspace, "beta", "workspace"),
	} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("工作区目录未创建 %s: %v", dir, err)
		}
	}
}

func TestManagerInitFromConfigRejectsInvalidConfig(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	if err := m.InitFromConfig(nil); err == nil {
		t.Fatal("空配置应报错")
	}
	if err := m.InitFromConfig(&agents.ManagerConfig{
		Workspace: "/ws",
		Provider:  "p",
		Providers: map[string]*common.ProviderConfig{"p": {DefaultModel: "m"}},
		Agents:    []*common.AgentConfig{{Name: "same"}, {Name: "same"}},
	}); err == nil || !strings.Contains(err.Error(), "duplicated") {
		t.Fatalf("重复 agent 名应报错: %v", err)
	}
	if err := m.InitFromConfig(&agents.ManagerConfig{
		Workspace: "/ws",
		Provider:  "p",
		Agent:     "missing",
		Providers: map[string]*common.ProviderConfig{"p": {DefaultModel: "m"}},
		Agents:    []*common.AgentConfig{{Name: "alpha"}},
	}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("默认 agent 不存在应报错: %v", err)
	}
}

func TestManagerComposesComponents(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	if m.DB() == nil || m.Bus() == nil || m.Agents() == nil || m.Channels() == nil ||
		m.Delegation() == nil || m.DelegationTasks() == nil ||
		m.UIBridge() == nil || m.UIApproval() == nil {
		t.Fatal("Manager 应组合全部功能组件")
	}
	if err := m.DB().Session().SessionSave(context.Background(), &db.Session{
		SessionID: "s-1", Channel: "ws", AccountID: "u1", ChatID: "c1", UserID: "u1",
	}); err != nil {
		t.Fatalf("数据库组件不可用: %v", err)
	}
	if got := m.DB().Session().SessionQueryByID(context.Background(), "s-1"); got == nil {
		t.Fatal("写入的会话应能读回")
	}
	if err := m.InitializeChannels(context.Background(), &channel.ChannelsConfig{}); err != nil {
		t.Fatalf("空通道配置应正常初始化: %v", err)
	}
}

func TestManagerStartRunsAgentAndPersistsSession(t *testing.T) {
	m, _ := newTestManager(t)

	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.Input.Metadata == nil {
			state.Input.Metadata = messages.NewMetaData()
		}
		state.Input.Metadata.SetThreadID("th-1")
		state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
		state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
		done := state.BuildEvent()
		done.Type = messages.EventMessageCompleted
		done.EventID = "item-1"
		done.Message = &messages.Message{Role: messages.RoleAssistant, Content: "新回答"}
		state.EventHandler(done)
		state.AddNewMessage(done.Message)
		return nil
	}
	m.Agents().RegisterAgent(agent, true)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer m.Stop()

	sub, err := m.Bus().SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	input := &messages.InputMessage{
		ID:      "req-1",
		Content: "你好",
		Sender: &messages.Sender{
			Session:   "s-1",
			Channel:   "ws",
			AccountID: "web",
			SenderID:  "u1",
			ChatID:    "c1",
		},
	}
	if err := m.Bus().PushInptMessage(ctx, input); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	for {
		event, ok := sub.Consume(waitCtx)
		if !ok || event == nil {
			t.Fatal("等待 finished 事件超时")
		}
		if event.Type == messages.EventFinished {
			break
		}
	}

	store := m.DB().Session()
	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || turn.Answer != "新回答" || !turn.IsCompleted ||
		turn.TurnID != "turn-1" || turn.RunTurnID != "run-1" ||
		turn.ThreadID != "th-1" || turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("turn 记录不符: %+v", turn)
	}
	if th := store.ThreadQueryByID(ctx, "th-1"); th == nil || th.SessionID != "s-1" {
		t.Fatalf("thread 未保存: %+v", th)
	}
	if s := store.SessionQueryByID(ctx, "s-1"); s == nil || s.Channel != "ws" {
		t.Fatalf("会话未保存: %+v", s)
	}
}

type fakeDelegationExecutor struct {
	delegated chan *messages.DelegationRequest
}

func (f *fakeDelegationExecutor) Delegate(_ context.Context, req *messages.DelegationRequest) (*messages.DelegationResult, error) {
	select {
	case f.delegated <- req:
	default:
	}
	return &messages.DelegationResult{TaskID: "task-1", SessionID: "delegated-1", AckText: "已受理"}, nil
}

func (f *fakeDelegationExecutor) CancelLatest(
	context.Context, messages.ExecutorType, messages.DelegationOrigin,
) (bool, error) {
	return false, nil
}

func TestManagerDelegationLayerHandlesDelegatedInput(t *testing.T) {
	m, _ := newTestManager(t)
	executor := &fakeDelegationExecutor{delegated: make(chan *messages.DelegationRequest, 1)}
	if err := m.Delegation().Register(messages.ExecutorWeb, executor); err != nil {
		t.Fatalf("注册数字分身执行器失败: %v", err)
	}
	agent := newFakeAgent("codex")
	m.Agents().RegisterAgent(agent, true)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer m.Stop()
	// 通道管理器发送提示需要 TextSender，测试里不注册具体渠道，提示失败会被忽略。

	input := &messages.InputMessage{
		ID:      "req-2",
		Content: "查一下订单",
		Sender: &messages.Sender{
			Session:   "s-2",
			Channel:   "wxcom",
			AccountID: "bot-1",
			SenderID:  "u1",
			ChatID:    "wx-c1",
		},
		DelegationPolicy: &messages.DigitalTwinPolicy{Enabled: true, Mode: messages.DelegationModeRead},
	}
	if err := m.Bus().PushInptMessage(ctx, input); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	select {
	case got := <-executor.delegated:
		if got.Content != "查一下订单" || got.Origin.Channel != "wxcom" {
			t.Fatalf("委派请求不符: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("数字分身接入层应把消息交给执行器")
	}
	select {
	case state := <-agent.prompted:
		t.Fatalf("已被分身消费的消息不应再进入 agent: %+v", state)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestManagerSyncInputResolvesUIApproval(t *testing.T) {
	m, _ := newTestManager(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	sub, err := m.Bus().SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	origin := &messages.DelegationOrigin{
		Channel:   "wxcom:bot",
		AccountID: "bot-1",
		ChatID:    "wx-c1",
		SenderID:  "u1",
	}
	done := make(chan string, 1)
	go func() {
		decision, waitErr := m.UIApproval().Wait(ctx, "ws", "ws_u1_c1", origin, &tools.UIPendingApproval{
			ActionID: "delete",
			Title:    "删除打样单",
			Summary:  "删除打样单「A001」",
			Token:    "token-1",
		})
		if waitErr != nil {
			done <- waitErr.Error()
			return
		}
		done <- decision
	}()

	event, ok := sub.Consume(ctx)
	if !ok || event == nil || event.Message == nil {
		t.Fatal("等待审批事件超时")
	}
	approvalID := event.Message.ApprovalID

	result, err := m.Bus().SyncInput(ctx, &messages.InputEvent{
		InputEventID:     "in-1",
		EventType:        messages.InputEventTypeApproval,
		Sender:           &messages.Sender{Channel: origin.Channel, ChatID: origin.ChatID, SenderID: origin.SenderID},
		ApprovalID:       approvalID,
		ApprovalDecision: true,
		ApprovalResult:   "accept",
	})
	if err != nil {
		t.Fatalf("同步输入处理失败: %v", err)
	}
	if result == nil || !result.ApprovalRecived {
		t.Fatalf("审批回执应被界面审批门认领: %+v", result)
	}
	select {
	case decision := <-done:
		if decision != "accept" {
			t.Fatalf("审批决定应为 accept，实际 %s", decision)
		}
	case <-time.After(time.Second):
		t.Fatal("审批等待未被唤醒")
	}

	if handled, resolveErr := m.ResolveApproval("ws_u1_c1", "unknown", "accept"); handled || resolveErr != nil {
		t.Fatalf("未知审批应交回原有流程: handled=%v err=%v", handled, resolveErr)
	}
}

func TestManagerSetPathMapperAndAttachTools(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	mapper := files.NewPathMapper(&files.PathMapConfig{Mappings: []files.PathMapping{
		{Host: "/host/agentA/workspace", Container: "/workspace"},
		{Host: "/host/agentA/tmp", Container: "/tmp"},
	}})
	m.SetPathMapper("agentA", mapper)

	tmpDir, ok := m.AgentTmpDir("agentA")
	if !ok || tmpDir != "/host/agentA/tmp" {
		t.Fatalf("应返回 /tmp 宿主机目录，实际 %q ok=%v", tmpDir, ok)
	}
	if _, ok := m.AgentTmpDir("missing"); ok {
		t.Fatal("未知 agent 不应有 tmp 目录")
	}

	agent := newToolRegistrarAgent("agentA")
	m.AttachTools(agent)

	if names := agent.toolNames["base"]; len(names) != 1 || names[0] != "send_file" {
		t.Fatalf("base 工具组应挂载 send_file，实际 %v", names)
	}
	ui := agent.toolNames["ui"]
	if len(ui) != 3 {
		t.Fatalf("ui 工具组应挂载 3 个工具，实际 %v", ui)
	}
	for _, want := range []string{"ui_observe", "ui_act", "ui_navigate"} {
		found := false
		for _, name := range ui {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("ui 工具组缺少 %s，实际 %v", want, ui)
		}
	}
	cronTools := agent.toolNames["cron"]
	if len(cronTools) != 3 {
		t.Fatalf("cron 工具组应挂载 3 个工具，实际 %v", cronTools)
	}
	for _, want := range []string{"task_add", "task_list", "task_delete"} {
		found := false
		for _, name := range cronTools {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("cron 工具组缺少 %s，实际 %v", want, cronTools)
		}
	}
}

// 默认排队上限对齐旧版：单会话 32 条，超出直接回终态繁忙提示。
func TestManagerDefaultWorkerLimitsRejectOverflow(t *testing.T) {
	m, _ := newTestManager(t)
	release := make(chan struct{})
	agent := newFakeAgent("codex")
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		<-release
		return nil
	}
	m.Agents().RegisterAgent(agent, true)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer m.Stop()

	sub, err := m.Bus().SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	push := func(reqID string) {
		_ = m.Bus().PushInptMessage(ctx, &messages.InputMessage{
			ID:      reqID,
			Content: "排队测试",
			Sender:  &messages.Sender{Session: "s-1", Channel: "ws", AccountID: "web", ChatID: "c-1", SenderID: "u-1"},
		})
	}
	push("req-running")
	select {
	case <-agent.prompted:
	case <-time.After(2 * time.Second):
		t.Fatal("首个请求未开始执行")
	}
	for i := 0; i < 33; i++ {
		push(fmt.Sprintf("req-%d", i))
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	for {
		event, ok := sub.Consume(waitCtx)
		if !ok || event == nil {
			t.Fatal("等待繁忙拒绝事件超时")
		}
		if event.Type == messages.EventError && event.Terminal {
			if event.ReqID != "req-32" || event.Message.Content != "请求繁忙,请稍后再试" {
				t.Fatalf("超限拒绝事件不符: %+v", event)
			}
			break
		}
	}
	close(release)
	waitForCondition(t, func() bool { return !m.Agents().IsSessionRunning("s-1") })
}

func TestManagerCronManagerStartsAndStopsWithManager(t *testing.T) {
	m, _ := newTestManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	task := &db.Task{Name: "日报", Enabled: true, Cron: "0 0 9 * * *", SessionID: "s-cron", Content: "生成日报"}
	if err := m.CronManager().SaveTask(task); err != nil {
		t.Fatalf("保存定时任务失败: %v", err)
	}
	if _, ok := m.CronManager().NextRun(task.ID); !ok {
		t.Fatal("任务应已挂载调度")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if _, ok := m.CronManager().NextRun(task.ID); ok {
		t.Fatal("Manager.Stop 后不应保留定时任务调度")
	}
}

func TestManagerAgentTmpDirs(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()
	for _, name := range []string{"agentA", "agentB"} {
		m.SetPathMapper(name, files.NewPathMapper(&files.PathMapConfig{Mappings: []files.PathMapping{
			{Host: "/host/" + name + "/workspace", Container: "/workspace"},
			{Host: "/host/" + name + "/tmp", Container: "/tmp"},
		}}))
	}

	got := m.agentTmpDirs()
	slices.Sort(got)
	want := []string{"/host/agentA/tmp", "/host/agentB/tmp"}
	if !slices.Equal(got, want) {
		t.Fatalf("应返回所有 agent 的 tmp 目录，实际 %v", got)
	}
}

func TestManagerAgentFS(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.SetPathMapper("agentA", files.NewPathMapper(&files.PathMapConfig{Mappings: []files.PathMapping{
		{Host: workspace, Container: "/workspace"},
	}}))

	fs, ok := m.AgentFS("agentA")
	if !ok || fs == nil {
		t.Fatal("已配置路径映射的 agent 应返回 AgentFS")
	}
	if items, err := fs.List("/workspace"); err != nil || len(items) != 1 || items[0].Name != "a.txt" {
		t.Fatalf("列目录不符: items=%+v err=%v", items, err)
	}
	if _, ok := m.AgentFS("missing"); ok {
		t.Fatal("未配置路径映射的 agent 不应有 AgentFS")
	}
	m.SetPathMapper("noop", files.NewPathMapper(nil))
	if _, ok := m.AgentFS("noop"); ok {
		t.Fatal("空映射不应提供 AgentFS")
	}
}

type fakeResumer struct {
	reqs []delegation.ResumeRequest
}

func (r *fakeResumer) ResumeDelegation(_ context.Context, req delegation.ResumeRequest) (messages.DelegationContext, error) {
	r.reqs = append(r.reqs, req)
	updated := req.Delegation
	updated.TargetID = "viewer-new"
	return updated, nil
}

func TestManagerSetDelegationResumer(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()
	ctx := context.Background()

	if _, err := m.DelegationTasks().ResumeDelegation(ctx, delegation.ResumeRequest{}); err == nil {
		t.Fatal("未注入执行器恢复适配层时应报错")
	}

	resumer := &fakeResumer{}
	m.SetDelegationResumer(resumer)
	updated, err := m.DelegationTasks().ResumeDelegation(ctx, delegation.ResumeRequest{
		ReqID:     "task-1",
		SessionID: "s-1",
		UserID:    "u1",
		Delegation: messages.DelegationContext{
			TaskID:   "task-1",
			Executor: messages.ExecutorWeb,
			Mode:     messages.DelegationModeAction,
			Origin:   &messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-c1", SenderID: "u1"},
		},
	})
	if err != nil {
		t.Fatalf("注入 resumer 后应能恢复任务: %v", err)
	}
	if updated.TargetID != "viewer-new" || len(resumer.reqs) != 1 || resumer.reqs[0].ReqID != "task-1" {
		t.Fatalf("恢复结果不符: updated=%+v reqs=%+v", updated, resumer.reqs)
	}
	if !m.DelegationTasks().HasActiveTask("u1") {
		t.Fatal("恢复后任务应重新纳入跟踪")
	}
}

// 组合根挂载的 UIEventExtension 把 userMessage 页面事件批次转成 ui_event 工具调用，
// 落库事件也应是转换后的形态。
func TestManagerConvertsUIEventMessage(t *testing.T) {
	m, _ := newTestManager(t)
	uiContent := `<ui_events>{"v":1,"events":[{"ts":1,"view":"V1","event":"selection.change"}]}</ui_events>`
	agent := newFakeAgent("codex")
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		if state.Input.Metadata == nil {
			state.Input.Metadata = messages.NewMetaData()
		}
		state.Input.Metadata.SetThreadID("th-ui")
		state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-ui")
		state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-ui")
		ev := state.BuildEvent()
		ev.EventID = "item-ui"
		ev.Type = messages.EventUserMessageCompleted
		ev.Message = &messages.Message{Role: messages.RoleUser, Content: uiContent}
		state.EventHandler(ev)
		return nil
	}
	m.Agents().RegisterAgent(agent, true)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer m.Stop()

	sub, err := m.Bus().SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	input := &messages.InputMessage{
		ID:      "req-ui",
		Content: uiContent,
		Sender: &messages.Sender{
			Session:   "s-ui",
			Channel:   "ws",
			AccountID: "web",
			SenderID:  "u1",
			ChatID:    "c1",
		},
	}
	if err := m.Bus().PushInptMessage(ctx, input); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	var got *messages.Event
	for {
		ev, ok := sub.Consume(waitCtx)
		if !ok || ev == nil {
			t.Fatal("等待事件超时")
		}
		if ev.EventID == "item-ui" {
			got = ev
			break
		}
	}
	if got.Type != messages.EventToolCompleted || len(got.Message.ToolCalls) != 1 ||
		got.Message.ToolCalls[0].Name != "ui_event" {
		t.Fatalf("页面事件应转换成 ui_event 工具调用事件: %+v", got)
	}
	// turn_events 与旧版一致，只保存 codex 协议事件；纯业务事件不落这张表。
	events, err := m.DB().Session().TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-ui"}})
	if err != nil {
		t.Fatalf("查询落库事件失败: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("无 codex method 的业务事件不应写 turn_events: %+v", events)
	}
}

func waitForCondition(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

type managerTaskObserver struct {
	started []string
	ended   []string
}

func (o *managerTaskObserver) TaskStarted(userID string) { o.started = append(o.started, userID) }
func (o *managerTaskObserver) TaskEnded(userID string)   { o.ended = append(o.ended, userID) }

func TestManagerReusesProvidedDataAndTaskObserver(t *testing.T) {
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "manager.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	data := db.NewData(storage)
	observer := &managerTaskObserver{}
	m := New(Options{Data: data, DelegationTaskObserver: observer})
	defer m.Stop()

	if m.DB() != data {
		t.Fatal("应复用传入的 db.Data")
	}
	m.DelegationTasks().Track(delegation.Task{ReqID: "task-1", UserID: "u1"})
	if len(observer.started) != 1 || observer.started[0] != "u1" {
		t.Fatalf("DelegationTaskObserver 未收到任务开始: %+v", observer.started)
	}
}

type nopAgentConn struct{ id string }

func (c nopAgentConn) ID() string                         { return c.id }
func (c nopAgentConn) Send(*agentprotocol.Envelope) error { return nil }
func (c nopAgentConn) Close()                             {}

func TestManagerRegisterRemoteAgentAttachesUITools(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	agent := remote.NewAgent("local:u1:codex", "u1", agentprotocol.AgentProfile{
		Profile: "codex",
		Name:    "本机 Codex",
	}, nopAgentConn{id: "conn-1"})
	m.RegisterRemoteAgent(agent)

	got, ok := m.Agents().GetAgent("local:u1:codex")
	if !ok || got != agent {
		t.Fatalf("远程 agent 未注册: %+v", got)
	}
	names := make(map[string]bool)
	for _, def := range agent.ToolDefinitions() {
		names[def.Name] = true
		if def.NamespaceDesc == "" {
			t.Fatalf("工具定义应带命名空间说明: %+v", def)
		}
	}
	for _, want := range []string{"ui_observe", "ui_act", "ui_navigate"} {
		if !names[want] {
			t.Fatalf("远程 agent 缺少界面工具 %q: %v", want, names)
		}
	}
	if names["send_file"] {
		t.Fatal("远程 agent 不应挂服务端 send_file（本机产出文件走 /ws/agent/files 上传）")
	}

	m.UnregisterRemoteAgent("local:u1:codex")
	if _, ok := m.Agents().GetAgent("local:u1:codex"); ok {
		t.Fatal("远程 agent 注销后仍可查到")
	}
}

func TestManagerRegisterRemoteAgentReattachDoesNotDuplicateUITools(t *testing.T) {
	m, _ := newTestManager(t)
	defer m.Stop()

	agent := remote.NewAgent("local:u1:codex", "u1", agentprotocol.AgentProfile{
		Profile: "codex",
		Name:    "本机 Codex",
	}, nopAgentConn{id: "conn-1"})
	m.RegisterRemoteAgent(agent)
	first := len(agent.ToolDefinitions())

	// 断线宽限期重连：同一 Agent 注销后重新注册，界面工具不应重复追加
	m.UnregisterRemoteAgent("local:u1:codex")
	m.RegisterRemoteAgent(agent)
	if got := len(agent.ToolDefinitions()); got != first {
		t.Fatalf("重新注册后工具数量 = %d, want %d", got, first)
	}
	if _, ok := m.Agents().GetAgent("local:u1:codex"); !ok {
		t.Fatal("重新注册后远程 agent 应可查到")
	}
}
