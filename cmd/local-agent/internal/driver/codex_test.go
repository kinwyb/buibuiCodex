package driver

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeCodexRunner struct {
	mu         sync.Mutex
	initCalled bool
	closed     bool
	skills     []messages.Skill
	registered map[string][]tools.Tool
	descs      map[string]string
	promptFn   func(ctx context.Context, state *common.AgentMessage) error
	steered    []string
	cancelled  []string
	approved   []string
	answered   []string
}

func newFakeCodexRunner() *fakeCodexRunner {
	return &fakeCodexRunner{registered: make(map[string][]tools.Tool), descs: make(map[string]string)}
}

func (f *fakeCodexRunner) Init() error {
	f.mu.Lock()
	f.initCalled = true
	f.mu.Unlock()
	return nil
}

func (f *fakeCodexRunner) Skills(context.Context) ([]messages.Skill, error) { return f.skills, nil }

func (f *fakeCodexRunner) Prompt(ctx context.Context, state *common.AgentMessage) error {
	if f.promptFn != nil {
		return f.promptFn(ctx, state)
	}
	return nil
}

func (f *fakeCodexRunner) Steer(_ context.Context, state *common.AgentMessage) error {
	f.mu.Lock()
	f.steered = append(f.steered, state.Input.Content)
	f.mu.Unlock()
	return nil
}

func (f *fakeCodexRunner) Cancel(_ context.Context, sessionID string) error {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, sessionID)
	f.mu.Unlock()
	return nil
}

func (f *fakeCodexRunner) Approve(approvalID any, decision messages.ApprovalDecision) error {
	f.mu.Lock()
	f.approved = append(f.approved, string(decision))
	f.mu.Unlock()
	return nil
}

func (f *fakeCodexRunner) AnswerUserInput(requestID any, answers map[string][]string) error {
	f.mu.Lock()
	f.answered = append(f.answered, "answered")
	f.mu.Unlock()
	return nil
}

func (f *fakeCodexRunner) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeCodexRunner) RegisterTool(namespace, desc string, ts ...tools.Tool) {
	f.mu.Lock()
	f.registered[namespace] = append(f.registered[namespace], ts...)
	if desc != "" {
		f.descs[namespace] = desc
	}
	f.mu.Unlock()
}

func (f *fakeCodexRunner) RegisterToolGroup(group *tools.ToolGroup) {
	f.RegisterTool(group.Namespace, group.Desc, group.Tools...)
}

func (f *fakeCodexRunner) toolsOf(namespace string) []tools.Tool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tools.Tool(nil), f.registered[namespace]...)
}

type fakeInvoker struct {
	mu    sync.Mutex
	reqID string
	name  string
}

func (f *fakeInvoker) CallTool(_ context.Context, reqID, name string, _ map[string]any) (string, error) {
	f.mu.Lock()
	f.reqID = reqID
	f.name = name
	f.mu.Unlock()
	return "tool-result", nil
}

func newTestCodexDriver(t *testing.T, cfg CodexConfig, runner *fakeCodexRunner) *Codex {
	t.Helper()
	d := NewCodex(cfg)
	d.newAgent = func(CodexConfig) codexRunner { return runner }
	if err := d.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v", err)
	}
	return d
}

func TestCodexDriverRegistersServerTools(t *testing.T) {
	runner := newFakeCodexRunner()
	d := newTestCodexDriver(t, CodexConfig{ProfileID: "codex"}, runner)
	if !runner.initCalled {
		t.Fatal("Start 应调用 codex Init")
	}

	invoker := &fakeInvoker{}
	d.SetServerTools([]protocol.ToolDefinition{{
		Namespace:     "ui",
		NamespaceDesc: "操作 Web 界面",
		Name:          "ui_observe",
		Description:   "取快照",
		Input:         common.ToolInput{Type: "object"},
	}}, invoker)

	uiTools := runner.toolsOf("ui")
	if len(uiTools) != 1 || uiTools[0].Name() != "ui_observe" {
		t.Fatalf("注册的工具 = %+v", uiTools)
	}
	if runner.descs["ui"] != "操作 Web 界面" {
		t.Fatalf("命名空间描述 = %q，应带服务端下发的工具组说明", runner.descs["ui"])
	}
	state := common.NewAgentMessage(&messages.InputMessage{ID: "req-1", Sender: &messages.Sender{Session: "s-1"}})
	result, err := uiTools[0].Execute(context.Background(), state, nil)
	if err != nil || result != "tool-result" {
		t.Fatalf("Execute = %q err=%v", result, err)
	}
	if invoker.reqID != "req-1" || invoker.name != "ui_observe" {
		t.Fatalf("invoker = %q/%q", invoker.reqID, invoker.name)
	}
}

func TestCodexDriverStartTurnBuildsRequestAndStampsMetadata(t *testing.T) {
	runner := newFakeCodexRunner()
	var gotState *common.AgentMessage
	runner.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		gotState = state
		ev := messages.NewEvent(messages.EventMessageDelta)
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "hi"}
		state.EventHandler(ev)
		return nil
	}
	d := newTestCodexDriver(t, CodexConfig{ProfileID: "codex"}, runner)

	var emitted []*messages.Event
	err := d.StartTurn(context.Background(), TurnRequest{
		UserID:    "u1",
		SessionID: "s-1",
		ReqID:     "req-1",
		ThreadID:  "th-1",
		Content:   "hello",
		Skills:    []messages.Skill{{Name: "digital-twin-response", Path: "/skills/digital-twin-response"}},
		Metadata:  messages.NewMetaData(),
	}, func(ev *messages.Event) { emitted = append(emitted, ev) })
	if err != nil {
		t.Fatalf("StartTurn error = %v", err)
	}
	if gotState == nil || gotState.Input.ID != "req-1" || gotState.Input.Content != "hello" ||
		gotState.SessionID != "s-1" || gotState.Input.ThreadID() != "th-1" {
		t.Fatalf("agent 输入 = %+v", gotState)
	}
	if len(emitted) != 1 || emitted[0].Message.Content != "hi" {
		t.Fatalf("emitted = %+v", emitted)
	}
	if emitted[0].Metadata == nil || emitted[0].Metadata.ThreadID() != "th-1" {
		t.Fatalf("事件应补齐 thread_id: %+v", emitted[0].Metadata)
	}
}

func TestCodexDriverControlDelegation(t *testing.T) {
	runner := newFakeCodexRunner()
	d := newTestCodexDriver(t, CodexConfig{ProfileID: "codex"}, runner)
	d.mu.Lock()
	d.turns["req-1"] = &codexTurn{sessionID: "s-1", state: common.NewAgentMessage(&messages.InputMessage{ID: "req-1", Sender: &messages.Sender{Session: "s-1"}})}
	d.mu.Unlock()

	if err := d.Steer(context.Background(), "req-1", "追加"); err != nil {
		t.Fatalf("Steer error = %v", err)
	}
	if err := d.Cancel(context.Background(), "req-1"); err != nil {
		t.Fatalf("Cancel error = %v", err)
	}
	if err := d.Approve("ap-1", messages.ApprovalAccept); err != nil {
		t.Fatalf("Approve error = %v", err)
	}
	if err := d.AnswerUserInput("q-1", map[string][]string{"id": {"A"}}); err != nil {
		t.Fatalf("AnswerUserInput error = %v", err)
	}
	if len(runner.steered) != 1 || runner.steered[0] != "追加" {
		t.Fatalf("steered = %v", runner.steered)
	}
	if len(runner.cancelled) != 1 || runner.cancelled[0] != "s-1" {
		t.Fatalf("cancelled = %v", runner.cancelled)
	}
	if len(runner.approved) != 1 || len(runner.answered) != 1 {
		t.Fatalf("approved=%v answered=%v", runner.approved, runner.answered)
	}
	if err := d.Close(); err != nil || !runner.closed {
		t.Fatalf("Close err=%v closed=%v", err, runner.closed)
	}
}

func TestCodexDriverSendFileToolUploadsAndEmits(t *testing.T) {
	runner := newFakeCodexRunner()
	var uploadedName string
	d := newTestCodexDriver(t, CodexConfig{
		ProfileID: "codex",
		UploadFile: func(_ context.Context, name string, r io.Reader) (*api.UploadedFile, error) {
			uploadedName = name
			data, _ := io.ReadAll(r)
			if string(data) != "hello" {
				t.Errorf("上传内容 = %q", data)
			}
			return &api.UploadedFile{ID: "file-1", Name: name, Size: int64(len(data)), URL: "/ws/files/file-1"}, nil
		},
	}, runner)

	var sendFile tools.Tool
	for _, tool := range runner.toolsOf("base") {
		if tool.Name() == "send_file" {
			sendFile = tool
		}
	}
	if sendFile == nil {
		t.Fatal("Start 应注册 send_file 工具")
	}

	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	emitted := make(chan *messages.Event, 1)
	d.mu.Lock()
	d.turns["req-1"] = &codexTurn{sessionID: "s-1", emit: func(ev *messages.Event) { emitted <- ev }}
	d.mu.Unlock()

	state := common.NewAgentMessage(&messages.InputMessage{ID: "req-1", Sender: &messages.Sender{Session: "s-1"}})
	result, err := sendFile.Execute(context.Background(), state, map[string]any{"path": path, "caption": "报告"})
	if err != nil || result != "文件已发送: report.txt" {
		t.Fatalf("send_file = %q err=%v", result, err)
	}
	if uploadedName != "report.txt" {
		t.Fatalf("uploadedName = %q", uploadedName)
	}
	ev := <-emitted
	if ev.Type != messages.EventToolCompleted || ev.Message == nil || len(ev.Message.Media) != 1 ||
		ev.Message.Media[0].URL != "/ws/files/file-1" ||
		ev.Message.Media[0].Metadata.GetString("fileID") != "file-1" {
		t.Fatalf("send_file 事件 = %+v", ev)
	}
}
