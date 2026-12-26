package ext

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

func newTestSessionDB(t *testing.T) db.ISession {
	t.Helper()
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "ext-test.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	data := db.NewData(storage)
	t.Cleanup(data.Close)
	return data.Session()
}

func newTestState(id, sessionID, content string) *common.AgentMessage {
	input := &messages.InputMessage{
		ID:      id,
		Content: content,
		Sender: &messages.Sender{
			Session:   sessionID,
			Channel:   "ws",
			AccountID: "acc",
			ChatID:    "chat",
			SenderID:  "user",
		},
		Metadata: messages.NewMetaData(),
	}
	return common.NewAgentMessage(input)
}

// newDelegatedState 构造一条数字分身委派消息（同一执行器 session 下按来源区分 thread）。
func newDelegatedState(id, sessionID, content, account string) *common.AgentMessage {
	state := newTestState(id, sessionID, content)
	state.Input.Delegation = &messages.DelegationContext{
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
	return state
}

type fakeAnswer struct {
	id      any
	answers map[string][]string
}

// fakeAgent 是 ext 测试用的最小 IAgent 桩。
type fakeAgent struct {
	id       string
	promptFn func(ctx context.Context, state *common.AgentMessage) error

	mu      sync.Mutex
	answers []fakeAnswer
}

func (a *fakeAgent) AgentID() string { return a.id }

func (a *fakeAgent) Init() error { return nil }

func (a *fakeAgent) Skills(context.Context) ([]messages.Skill, error) { return nil, nil }

func (a *fakeAgent) Prompt(ctx context.Context, state *common.AgentMessage) error {
	if a.promptFn != nil {
		return a.promptFn(ctx, state)
	}
	return nil
}

func (a *fakeAgent) Approve(any, messages.ApprovalDecision) error { return nil }

func (a *fakeAgent) AnswerUserInput(id any, answers map[string][]string) error {
	a.mu.Lock()
	a.answers = append(a.answers, fakeAnswer{id: id, answers: answers})
	a.mu.Unlock()
	return nil
}

func (a *fakeAgent) Steer(context.Context, *common.AgentMessage) error { return nil }

func (a *fakeAgent) Cancel(context.Context, string) error { return nil }

func (a *fakeAgent) Stop() error { return nil }

func (a *fakeAgent) SetRawEventHandler(common.RawEventHandler) {}

func (a *fakeAgent) answerCalls() []fakeAnswer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]fakeAnswer(nil), a.answers...)
}
