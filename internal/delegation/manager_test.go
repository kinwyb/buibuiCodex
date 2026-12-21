package delegation

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type safeTextSender struct {
	mu       sync.Mutex
	channel  string
	chatID   string
	contents []string
	notify   chan string
}

func (s *safeTextSender) SendText(_ context.Context, channelName, chatID, content string) error {
	s.mu.Lock()
	s.channel = channelName
	s.chatID = chatID
	s.contents = append(s.contents, content)
	s.mu.Unlock()
	if s.notify != nil {
		select {
		case s.notify <- content:
		default:
		}
	}
	return nil
}

func (s *safeTextSender) wait(t *testing.T) string {
	t.Helper()
	select {
	case content := <-s.notify:
		return content
	case <-time.After(2 * time.Second):
		t.Fatal("等待数字分身回复超时")
		return ""
	}
}

type fakeObserver struct {
	mu      sync.Mutex
	started []string
	ended   []string
}

func (o *fakeObserver) TaskStarted(userID string) {
	o.mu.Lock()
	o.started = append(o.started, userID)
	o.mu.Unlock()
}

func (o *fakeObserver) TaskEnded(userID string) {
	o.mu.Lock()
	o.ended = append(o.ended, userID)
	o.mu.Unlock()
}

type fakeResumer struct {
	reqs    []ResumeRequest
	updated messages.DelegationContext
	err     error
}

func (r *fakeResumer) ResumeDelegation(_ context.Context, req ResumeRequest) (messages.DelegationContext, error) {
	r.reqs = append(r.reqs, req)
	if r.err != nil {
		return messages.DelegationContext{}, r.err
	}
	if r.updated.Origin == nil && r.updated.TaskID == "" {
		r.updated = req.Delegation
	}
	return r.updated, nil
}

func managerTaskEvent(reqID string, typ messages.EventType, content string, terminal bool) *messages.Event {
	return &messages.Event{
		ReqID:    reqID,
		Type:     typ,
		Terminal: terminal,
		Message:  &messages.Message{Role: messages.RoleAssistant, Content: content},
	}
}

func TestManagerRelaysFinalAnswerOnFinished(t *testing.T) {
	text := &safeTextSender{notify: make(chan string, 1)}
	mgr := NewManager(text, nil)
	origin := messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1"}
	mgr.Track(Task{ReqID: "task-1", UserID: "u1", SessionID: "s-1", Origin: origin})

	mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventMessageCompleted, "部分回答", false))
	mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventMessageCompleted, "最终回答", false))
	mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventFinished, "", false))

	if got := text.wait(t); got != "最终回答" {
		t.Fatalf("应回发最后一条完整回答，实际 %q", got)
	}
	if mgr.HasActiveTask("u1") {
		t.Fatal("finished 后任务应结束")
	}
}

func TestManagerRelaysTerminalError(t *testing.T) {
	text := &safeTextSender{notify: make(chan string, 1)}
	mgr := NewManager(text, nil)
	origin := messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1"}
	mgr.Track(Task{ReqID: "task-1", UserID: "u1", SessionID: "s-1", Origin: origin})

	// 非终态错误只记录，不结束任务
	mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventError, "瞬时错误", false))
	if !mgr.HasActiveTask("u1") {
		t.Fatal("非终态错误不应结束任务")
	}
	mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventError, "模型出错", true))
	if got := text.wait(t); got != "分身执行失败：模型出错" {
		t.Fatalf("失败回执不正确: %q", got)
	}
}

func TestManagerCancelsOnUserInputAndApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  messages.EventType
	}{
		{name: "提问", typ: messages.EventUserInput},
		{name: "审批", typ: messages.EventApproval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := &safeTextSender{notify: make(chan string, 1)}
			canceler := &fakeCanceler{}
			mgr := NewManager(text, canceler)
			origin := messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1"}
			mgr.Track(Task{ReqID: "task-1", UserID: "u1", SessionID: "s-1", Origin: origin})

			mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", tc.typ, "需要确认", false))
			if len(canceler.sessions) != 1 || canceler.sessions[0] != "s-1" {
				t.Fatalf("应取消常规会话: %v", canceler.sessions)
			}
			if got := text.wait(t); got != "当前任务需要人工确认，请在 Web 页面处理后重新发起" {
				t.Fatalf("提示不正确: %q", got)
			}
		})
	}
}

func TestManagerCancelLatestByOriginNotifiesObserver(t *testing.T) {
	canceler := &fakeCanceler{}
	observer := &fakeObserver{}
	mgr := NewManager(&safeTextSender{}, canceler, WithTaskObserver(observer))
	origin := messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1", SenderID: "u1"}
	other := messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-2", SenderID: "u1"}

	now := time.Now()
	mgr.Track(Task{ReqID: "old", UserID: "u1", SessionID: "s-old", Origin: origin, CreatedAt: now})
	mgr.Track(Task{ReqID: "new", UserID: "u1", SessionID: "s-new", Origin: origin, CreatedAt: now.Add(time.Second)})
	mgr.Track(Task{ReqID: "other", UserID: "u1", SessionID: "s-other", Origin: other, CreatedAt: now.Add(2 * time.Second)})

	handled, err := mgr.CancelLatest(context.Background(), origin)
	if err != nil || !handled {
		t.Fatalf("应取消来源会话最近任务: handled=%v err=%v", handled, err)
	}
	if len(canceler.sessions) != 1 || canceler.sessions[0] != "s-new" {
		t.Fatalf("应取消最近任务对应会话: %v", canceler.sessions)
	}
	if len(observer.started) != 3 || len(observer.ended) != 1 || observer.ended[0] != "u1" {
		t.Fatalf("观察者回调不符: started=%v ended=%v", observer.started, observer.ended)
	}
	handled, _ = mgr.CancelLatest(context.Background(), messages.DelegationOrigin{Channel: "wxcom:other"})
	if handled {
		t.Fatal("没有匹配来源的任务不应被取消")
	}
}

func TestManagerResumeDelegationRestoresTask(t *testing.T) {
	text := &safeTextSender{notify: make(chan string, 1)}
	resumer := &fakeResumer{
		updated: messages.DelegationContext{
			TaskID:   "task-1",
			Executor: messages.ExecutorWeb,
			TargetID: "viewer-new",
			Origin:   &messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1"},
		},
	}
	mgr := NewManager(text, nil, WithResumer(resumer))

	updated, err := mgr.ResumeDelegation(context.Background(), ResumeRequest{
		ReqID:     "task-1",
		SessionID: "s-1",
		UserID:    "web-u1",
		Delegation: messages.DelegationContext{
			TaskID:   "task-1",
			Executor: messages.ExecutorWeb,
			Origin:   &messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1"},
		},
	})
	if err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	if updated.TargetID != "viewer-new" || len(resumer.reqs) != 1 || resumer.reqs[0].UserID != "web-u1" {
		t.Fatalf("恢复结果不符: updated=%+v reqs=%+v", updated, resumer.reqs)
	}
	if !mgr.HasActiveTask("web-u1") {
		t.Fatal("恢复后任务应重新纳入跟踪")
	}

	mgr.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventFinished, "", false))
	if got := text.wait(t); got != "任务已完成，但系统未返回文本结果" {
		t.Fatalf("恢复任务 finished 应回发兜底文案: %q", got)
	}
}

func TestManagerResumeDelegationErrors(t *testing.T) {
	if _, err := NewManager(&safeTextSender{}, nil).ResumeDelegation(context.Background(), ResumeRequest{}); err == nil {
		t.Fatal("未注入 resumer 应报错")
	}
	resumer := &fakeResumer{err: errors.New("runner down")}
	mgr := NewManager(&safeTextSender{}, nil, WithResumer(resumer))
	_, err := mgr.ResumeDelegation(context.Background(), ResumeRequest{
		Delegation: messages.DelegationContext{Executor: messages.ExecutorWeb},
	})
	if err == nil || err.Error() != "runner down" {
		t.Fatalf("应透传执行器恢复错误: %v", err)
	}
	_, err = mgr.ResumeDelegation(context.Background(), ResumeRequest{
		Delegation: messages.DelegationContext{Executor: messages.ExecutorType("rpa")},
	})
	if err == nil {
		t.Fatal("不支持的执行器应报错")
	}
}

func TestManagerReplyDelegation(t *testing.T) {
	text := &safeTextSender{notify: make(chan string, 1)}
	mgr := NewManager(text, nil)
	origin := messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1"}
	if err := mgr.ReplyDelegation(context.Background(), origin, "已完成"); err != nil {
		t.Fatalf("回发失败: %v", err)
	}
	if got := text.wait(t); got != "已完成" {
		t.Fatalf("回发内容不正确: %q", got)
	}
}

func TestLayerTracksDelegatedTask(t *testing.T) {
	text := &safeTextSender{notify: make(chan string, 1)}
	exec := &fakeExecutor{result: &messages.DelegationResult{TaskID: "task-1", SessionID: "s-1"}}
	tasks := NewManager(text, nil)
	layer := New(exec, nil, text, nil, WithTaskManager(tasks))

	msg := directInput("查订单", &messages.DigitalTwinPolicy{Enabled: true, UserMap: map[string]string{"u1": "web-u1"}})
	if !layer.Handle(context.Background(), msg) {
		t.Fatal("策略启用时应由分身处理")
	}
	if !tasks.HasActiveTask("web-u1") {
		t.Fatal("委派成功后应登记任务")
	}
	_ = text.wait(t) // 受理回执

	tasks.HandleEvent(context.Background(), managerTaskEvent("task-1", messages.EventFinished, "", false))
	if got := text.wait(t); got != "任务已完成，但系统未返回文本结果" {
		t.Fatalf("委派任务结束回执不正确: %q", got)
	}
}
