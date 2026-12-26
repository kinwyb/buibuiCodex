package agents

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type approvalCall struct {
	id       any
	decision messages.ApprovalDecision
}

type answerCall struct {
	id      any
	answers map[string][]string
}

// fakeAgent 用函数桩模拟 common.IAgent。
type fakeAgent struct {
	id string

	promptFn func(ctx context.Context, state *common.AgentMessage) error

	mu        sync.Mutex
	steerErr  error
	steered   []*common.AgentMessage
	cancelled []string
	approved  []approvalCall
	answered  []answerCall
	skills    []messages.Skill
	stopped   bool
	initCalls int
	initErr   error

	prompted        chan *common.AgentMessage
	unknownResolver common.UnknownTurnStateResolver
}

func newFakeAgent(id string) *fakeAgent {
	return &fakeAgent{
		id:       id,
		prompted: make(chan *common.AgentMessage, 8),
	}
}

func (a *fakeAgent) AgentID() string { return a.id }

func (a *fakeAgent) SetUnknownTurnStateResolver(resolver common.UnknownTurnStateResolver) {
	a.mu.Lock()
	a.unknownResolver = resolver
	a.mu.Unlock()
}

func (a *fakeAgent) resolveUnknownTurnState(turnID, runTurnID string) *common.AgentMessage {
	a.mu.Lock()
	resolver := a.unknownResolver
	a.mu.Unlock()
	if resolver == nil {
		return nil
	}
	return resolver(turnID, runTurnID)
}

func (a *fakeAgent) Init() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.initCalls++
	return a.initErr
}

func (a *fakeAgent) initCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.initCalls
}

func (a *fakeAgent) Skills(context.Context) ([]messages.Skill, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.skills, nil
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

func (a *fakeAgent) Approve(id any, decision messages.ApprovalDecision) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.approved = append(a.approved, approvalCall{id: id, decision: decision})
	return nil
}

func (a *fakeAgent) AnswerUserInput(id any, answers map[string][]string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answered = append(a.answered, answerCall{id: id, answers: answers})
	return nil
}

func (a *fakeAgent) Steer(_ context.Context, state *common.AgentMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.steerErr != nil {
		return a.steerErr
	}
	a.steered = append(a.steered, state)
	return nil
}

func (a *fakeAgent) Cancel(_ context.Context, sessionID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancelled = append(a.cancelled, sessionID)
	return nil
}

func (a *fakeAgent) Stop() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	return nil
}

func (a *fakeAgent) SetRawEventHandler(common.RawEventHandler) {}

func (a *fakeAgent) steeredCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steered)
}

func (a *fakeAgent) cancelledSessions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.cancelled...)
}

func newTestInput(id, session, content string) *messages.InputMessage {
	return &messages.InputMessage{
		ID:      id,
		Content: content,
		Sender: &messages.Sender{
			Session:   session,
			Channel:   "ws",
			AccountID: "acc",
			ChatID:    "chat",
			SenderID:  "user",
		},
		Metadata: messages.NewMetaData(),
	}
}

// newDelegatedTestInput 构造一条数字分身委派消息，来源由 account 区分。
func newDelegatedTestInput(id, session, content, account string) *messages.InputMessage {
	msg := newTestInput(id, session, content)
	msg.Delegation = &messages.DelegationContext{
		TaskID:   id,
		Executor: messages.ExecutorWeb,
		TargetID: "twin-user",
		Mode:     messages.DelegationModeRead,
		Origin: &messages.DelegationOrigin{
			Channel:   "wxcom:" + account,
			AccountID: account,
			ChatID:    "chat-" + account,
			SenderID:  "sender-" + account,
		},
	}
	return msg
}

// delegatedThreadKey 返回来源 account 在指定执行器会话下的 threadKey。
func delegatedThreadKey(session, account string) string {
	origin := &messages.DelegationOrigin{
		Channel:   "wxcom:" + account,
		AccountID: account,
		ChatID:    "chat-" + account,
		SenderID:  "sender-" + account,
	}
	return origin.ThreadKey(session)
}

func subscribeEvents(t *testing.T, bus *common.MessageBus) common.EventSubscriber {
	t.Helper()
	sub, err := bus.SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	t.Cleanup(sub.Close)
	return sub
}

func nextEvent(t *testing.T, sub common.EventSubscriber) *messages.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	event, ok := sub.Consume(ctx)
	if !ok || event == nil {
		t.Fatal("等待事件超时")
	}
	return event
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

// recordingExtension 记录扩展窗口的调用顺序，并可将各窗口委托给函数桩。
type recordingExtension struct {
	BaseExtension

	mu    sync.Mutex
	calls []string

	handleInputFn  func(ctx context.Context, msg *messages.InputMessage) bool
	beforePromptFn func(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error
	supplementFn   func(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event)
	afterPromptFn  func(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error)
	onCancelFn     func(ctx context.Context, state *common.AgentMessage, agent common.IAgent)
}

func (e *recordingExtension) record(name string) {
	e.mu.Lock()
	e.calls = append(e.calls, name)
	e.mu.Unlock()
}

func (e *recordingExtension) recorded() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}

func (e *recordingExtension) HandleInput(ctx context.Context, msg *messages.InputMessage) bool {
	e.record("HandleInput")
	if e.handleInputFn != nil {
		return e.handleInputFn(ctx, msg)
	}
	return false
}

func (e *recordingExtension) BeforePrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error {
	e.record("BeforePrompt")
	if e.beforePromptFn != nil {
		return e.beforePromptFn(ctx, state, agent)
	}
	return nil
}

func (e *recordingExtension) SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	e.record("SupplementEvent")
	if e.supplementFn != nil {
		e.supplementFn(ctx, state, agent, event)
	}
}

func (e *recordingExtension) AfterPrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error) {
	e.record("AfterPrompt")
	if e.afterPromptFn != nil {
		e.afterPromptFn(ctx, state, agent, err)
	}
}

func (e *recordingExtension) OnCancel(ctx context.Context, state *common.AgentMessage, agent common.IAgent) {
	e.record("OnCancel")
	if e.onCancelFn != nil {
		e.onCancelFn(ctx, state, agent)
	}
}
