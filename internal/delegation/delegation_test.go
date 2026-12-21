package delegation

import (
	"context"
	"errors"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeExecutor struct {
	reqs          []*messages.DelegationRequest
	result        *messages.DelegationResult
	err           error
	cancelOrigins []messages.DelegationOrigin
	cancelHandled bool
	cancelErr     error
}

func (f *fakeExecutor) Delegate(ctx context.Context, req *messages.DelegationRequest) (*messages.DelegationResult, error) {
	f.reqs = append(f.reqs, req)
	return f.result, f.err
}

func (f *fakeExecutor) CancelLatest(ctx context.Context, executor messages.ExecutorType, origin messages.DelegationOrigin) (bool, error) {
	f.cancelOrigins = append(f.cancelOrigins, origin)
	return f.cancelHandled, f.cancelErr
}

type fakeCanceler struct {
	sessions []string
}

func (f *fakeCanceler) Cancel(sessionID string) {
	f.sessions = append(f.sessions, sessionID)
}

type fakeTextSender struct {
	channel  string
	chatID   string
	contents []string
}

func (f *fakeTextSender) SendText(ctx context.Context, channelName, chatID, content string) error {
	f.channel = channelName
	f.chatID = chatID
	f.contents = append(f.contents, content)
	return nil
}

func directInput(content string, policy *messages.DigitalTwinPolicy) *messages.InputMessage {
	return &messages.InputMessage{
		ID:               "msg-1",
		Sender:           &messages.Sender{Channel: "wxcom:work", AccountID: "bot_1", SenderID: "u1", ChatID: "chat-1", ChatType: messages.ChatTypeDirect},
		Content:          content,
		Metadata:         messages.NewMetaData(),
		DelegationPolicy: policy,
	}
}

func TestHandleSkipsWhenPolicyDisabledOrMissing(t *testing.T) {
	exec := &fakeExecutor{}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	if layer.Handle(context.Background(), directInput("hello", nil)) {
		t.Fatal("未携带策略时不应分身")
	}
	if layer.Handle(context.Background(), directInput("hello", &messages.DigitalTwinPolicy{Enabled: false})) {
		t.Fatal("策略未启用时不应分身")
	}
	if len(exec.reqs) != 0 || len(text.contents) != 0 {
		t.Fatalf("不应触发委派或回复: reqs=%d texts=%v", len(exec.reqs), text.contents)
	}
}

func TestHandleDelegatesWhenPolicyEnabled(t *testing.T) {
	exec := &fakeExecutor{result: &messages.DelegationResult{AckText: "已受理"}}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	policy := &messages.DigitalTwinPolicy{
		Enabled: true,
		Mode:    messages.DelegationModeAction,
		UserMap: map[string]string{"u1": "web-u1"},
	}
	msg := directInput(" 查订单 ", policy)
	msg.AgentName = "main"
	msg.Media = []messages.Media{{Type: messages.MediaTypeImage, URL: "https://example.com/a.png"}}

	if !layer.Handle(context.Background(), msg) {
		t.Fatal("策略启用时应由分身处理")
	}
	if len(exec.reqs) != 1 {
		t.Fatalf("应发起 1 次委派，实际 %d", len(exec.reqs))
	}
	req := exec.reqs[0]
	if req.UserID != "web-u1" || req.Executor != messages.ExecutorWeb || req.Mode != messages.DelegationModeAction ||
		req.Content != "查订单" || req.AgentName != "main" || len(req.Media) != 1 {
		t.Fatalf("委派请求不正确: %+v", req)
	}
	if req.Origin.Channel != "wxcom:work" || req.Origin.AccountID != "bot_1" ||
		req.Origin.ChatID != "chat-1" || req.Origin.SenderID != "u1" || req.Origin.MessageID != "msg-1" {
		t.Fatalf("委派来源不正确: %+v", req.Origin)
	}
	if text.channel != "wxcom:work" || text.chatID != "chat-1" || len(text.contents) != 1 || text.contents[0] != "已受理" {
		t.Fatalf("回执不正确: %+v", text)
	}
}

func TestHandleDefaultAckWhenResultEmpty(t *testing.T) {
	exec := &fakeExecutor{result: &messages.DelegationResult{}}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	layer.Handle(context.Background(), directInput("hello", &messages.DigitalTwinPolicy{Enabled: true}))
	if len(text.contents) != 1 || text.contents[0] != "已转给在线数字分身，正在执行" {
		t.Fatalf("默认回执不正确: %v", text.contents)
	}
}

func TestHandleRejections(t *testing.T) {
	cases := []struct {
		name    string
		policy  *messages.DigitalTwinPolicy
		sender  messages.Sender
		content string
		want    string
	}{
		{
			name:    "仅私聊",
			policy:  &messages.DigitalTwinPolicy{Enabled: true, PrivateChatOnly: true},
			sender:  messages.Sender{SenderID: "u1", ChatID: "group-1", ChatType: messages.ChatTypeGroup},
			content: "hello",
			want:    "数字分身当前仅支持私聊",
		},
		{
			name:    "无权限",
			policy:  &messages.DigitalTwinPolicy{Enabled: true, AllowedSenders: []string{"u1"}},
			sender:  messages.Sender{SenderID: "u2", ChatID: "u2", ChatType: messages.ChatTypeDirect},
			content: "hello",
			want:    "你当前没有数字分身使用权限",
		},
		{
			name:    "未映射 Web 账号",
			policy:  &messages.DigitalTwinPolicy{Enabled: true, UserMap: map[string]string{"u1": ""}},
			sender:  messages.Sender{SenderID: "u1", ChatID: "u1", ChatType: messages.ChatTypeDirect},
			content: "hello",
			want:    "未找到你的 Web 账号绑定，请联系管理员",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exec := &fakeExecutor{}
			text := &fakeTextSender{}
			layer := New(exec, nil, text, nil)
			msg := &messages.InputMessage{
				Sender:           &tc.sender,
				Content:          tc.content,
				DelegationPolicy: tc.policy,
			}
			if !layer.Handle(context.Background(), msg) {
				t.Fatal("拒绝场景应视为已消费")
			}
			if len(exec.reqs) != 0 {
				t.Fatalf("拒绝场景不应委派: %+v", exec.reqs)
			}
			if len(text.contents) != 1 || text.contents[0] != tc.want {
				t.Fatalf("提示文本 = %v, 期望 %q", text.contents, tc.want)
			}
		})
	}
}

func TestHandleEmptyContentFallsThrough(t *testing.T) {
	exec := &fakeExecutor{}
	layer := New(exec, nil, &fakeTextSender{}, nil)
	policy := &messages.DigitalTwinPolicy{Enabled: true}
	if layer.Handle(context.Background(), directInput("   ", policy)) {
		t.Fatal("无正文消息应交给常规流程")
	}
	if len(exec.reqs) != 0 {
		t.Fatal("无正文消息不应委派")
	}
}

func TestHandleExecutorUnavailable(t *testing.T) {
	text := &fakeTextSender{}
	layer := New(nil, nil, text, nil)
	if !layer.Handle(context.Background(), directInput("hello", &messages.DigitalTwinPolicy{Enabled: true})) {
		t.Fatal("分身服务不可用应提示并消费消息")
	}
	if len(text.contents) != 1 || text.contents[0] != "数字分身服务当前不可用" {
		t.Fatalf("提示文本不正确: %v", text.contents)
	}
}

func TestHandleExecutorErrorText(t *testing.T) {
	exec := &fakeExecutor{err: messages.ErrTargetUnavailable}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)
	layer.Handle(context.Background(), directInput("hello", &messages.DigitalTwinPolicy{Enabled: true}))
	if len(text.contents) != 1 || text.contents[0] != "当前没有在线数字分身，请先登录 Web 系统并开启分身模式" {
		t.Fatalf("错误提示不正确: %v", text.contents)
	}
}

func TestHandleStopCommand(t *testing.T) {
	policy := &messages.DigitalTwinPolicy{Enabled: true}

	t.Run("停止分身任务", func(t *testing.T) {
		exec := &fakeExecutor{cancelHandled: true}
		canceler := &fakeCanceler{}
		text := &fakeTextSender{}
		layer := New(exec, canceler, text, nil)

		if !layer.Handle(context.Background(), directInput("停止", policy)) {
			t.Fatal("停止命令应被消费")
		}
		if len(exec.cancelOrigins) != 1 || exec.cancelOrigins[0].ChatID != "chat-1" {
			t.Fatalf("取消参数不正确: %+v", exec.cancelOrigins)
		}
		if len(canceler.sessions) != 0 {
			t.Fatalf("已停止分身任务时不应取消常规会话: %v", canceler.sessions)
		}
		if len(text.contents) != 1 || text.contents[0] != "已停止当前数字分身任务" {
			t.Fatalf("提示文本不正确: %v", text.contents)
		}
	})

	t.Run("停止常规处理", func(t *testing.T) {
		exec := &fakeExecutor{cancelHandled: false}
		canceler := &fakeCanceler{}
		text := &fakeTextSender{}
		layer := New(exec, canceler, text, nil)

		layer.Handle(context.Background(), directInput("stop", policy))
		if len(canceler.sessions) != 1 || canceler.sessions[0] != "wxcom:work_bot_1_chat-1_u1" {
			t.Fatalf("应取消常规会话: %v", canceler.sessions)
		}
		if len(text.contents) != 1 || text.contents[0] != "已停止当前处理" {
			t.Fatalf("提示文本不正确: %v", text.contents)
		}
	})
}

func TestHandleScheduledTaskStopIsDelegated(t *testing.T) {
	exec := &fakeExecutor{result: &messages.DelegationResult{}}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	msg := directInput("停止", &messages.DigitalTwinPolicy{Enabled: true})
	msg.Metadata.SetValue(messages.MetaDataTaskID, "task-1")

	if !layer.Handle(context.Background(), msg) {
		t.Fatal("定时任务消息应由分身处理")
	}
	if len(exec.reqs) != 1 {
		t.Fatalf("定时任务不应按停止命令拦截，应发起委派: %+v", exec.cancelOrigins)
	}
}

func TestHandleCancelErrorStillReplies(t *testing.T) {
	exec := &fakeExecutor{cancelErr: errors.New("boom"), cancelHandled: false}
	text := &fakeTextSender{}
	layer := New(exec, &fakeCanceler{}, text, nil)
	if !layer.Handle(context.Background(), directInput("停止", &messages.DigitalTwinPolicy{Enabled: true})) {
		t.Fatal("停止命令应被消费")
	}
	if len(text.contents) != 1 || text.contents[0] != "已停止当前处理" {
		t.Fatalf("取消失败后仍应提示: %v", text.contents)
	}
}
