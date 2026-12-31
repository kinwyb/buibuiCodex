package delegation

import (
	"context"
	"errors"
	"testing"
	"time"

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
	threads  []string // sessionID|threadKey
}

func (f *fakeCanceler) Cancel(sessionID string) {
	f.sessions = append(f.sessions, sessionID)
}

func (f *fakeCanceler) CancelThread(sessionID, threadKey string) bool {
	f.threads = append(f.threads, sessionID+"|"+threadKey)
	return true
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

type streamCall struct {
	channel  string
	reqID    string
	streamID string
	content  string
	finish   bool
}

// fakeStreamSender 同时实现 TextSender 与 StreamReplySender，用于验证流式占位/覆盖及文本兜底。
type fakeStreamSender struct {
	texts     []string
	streams   []streamCall
	streamErr error
	notify    chan streamCall
}

func (f *fakeStreamSender) SendText(_ context.Context, channelName, chatID, content string) error {
	f.texts = append(f.texts, content)
	return nil
}

func (f *fakeStreamSender) SendStream(_ context.Context, channelName, reqID, streamID, content string, finish bool) error {
	if f.streamErr != nil {
		return f.streamErr
	}
	call := streamCall{channel: channelName, reqID: reqID, streamID: streamID, content: content, finish: finish}
	f.streams = append(f.streams, call)
	if f.notify != nil {
		select {
		case f.notify <- call:
		default:
		}
	}
	return nil
}

func (f *fakeStreamSender) waitStream(t *testing.T) streamCall {
	t.Helper()
	select {
	case call := <-f.notify:
		return call
	case <-time.After(2 * time.Second):
		t.Fatal("等待流式覆盖回发超时")
		return streamCall{}
	}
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

func TestHandleDelegatesAckAsStreamBubble(t *testing.T) {
	exec := &fakeExecutor{result: &messages.DelegationResult{AckText: "已受理"}}
	text := &fakeStreamSender{}
	layer := New(exec, nil, text, nil)

	policy := &messages.DigitalTwinPolicy{Enabled: true, UserMap: map[string]string{"u1": "web-u1"}}
	if !layer.Handle(context.Background(), directInput("查订单", policy)) {
		t.Fatal("策略启用时应由分身处理")
	}
	if len(text.texts) != 0 {
		t.Fatalf("受理回执应走流式占位，不应另发文本: %v", text.texts)
	}
	if len(text.streams) != 1 {
		t.Fatalf("应发送 1 次流式受理回执，实际 %d", len(text.streams))
	}
	got := text.streams[0]
	if got.channel != "wxcom:work" || got.reqID != "msg-1" || got.streamID != "msg-1_dt" ||
		got.content != "已受理" || got.finish {
		t.Fatalf("流式受理回执不正确: %+v", got)
	}
}

func TestHandleAckFallsBackToTextWhenStreamFails(t *testing.T) {
	exec := &fakeExecutor{result: &messages.DelegationResult{AckText: "已受理"}}
	text := &fakeStreamSender{streamErr: errors.New("stream message update expired")}
	layer := New(exec, nil, text, nil)

	policy := &messages.DigitalTwinPolicy{Enabled: true, UserMap: map[string]string{"u1": "web-u1"}}
	if !layer.Handle(context.Background(), directInput("查订单", policy)) {
		t.Fatal("策略启用时应由分身处理")
	}
	if len(text.texts) != 1 || text.texts[0] != "已受理" {
		t.Fatalf("流式占位失败应退回普通文本: %v", text.texts)
	}
}

func TestHandleFixedUserOverridesSenderMapping(t *testing.T) {
	exec := &fakeExecutor{result: &messages.DelegationResult{AckText: "已受理"}}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	policy := &messages.DigitalTwinPolicy{
		Enabled:   true,
		UserMap:   map[string]string{"u1": "web-u1"},
		FixedUser: "employee-1",
	}
	for _, senderID := range []string{"u1", "u2"} {
		msg := directInput("查订单", policy)
		msg.Sender.SenderID = senderID
		msg.Sender.ChatID = "chat-" + senderID
		if !layer.Handle(context.Background(), msg) {
			t.Fatalf("sender %s 应委派给固定数字员工", senderID)
		}
	}
	if len(exec.reqs) != 2 {
		t.Fatalf("应发起 2 次委派，实际 %d", len(exec.reqs))
	}
	for i, req := range exec.reqs {
		if req.UserID != "employee-1" {
			t.Fatalf("第 %d 次委派应使用固定映射用户，实际 %q", i, req.UserID)
		}
	}
	if exec.reqs[0].Origin.SenderID != "u1" || exec.reqs[1].Origin.SenderID != "u2" {
		t.Fatalf("来源应保留真实发送者: %+v / %+v", exec.reqs[0].Origin, exec.reqs[1].Origin)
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

func TestHandleFallsBackToAgentWhenTwinUnavailable(t *testing.T) {
	exec := &fakeExecutor{err: messages.ErrTwinOffline}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	policy := &messages.DigitalTwinPolicy{Enabled: true, FallbackToAgent: true}
	msg := directInput("帮我看下今天订单", policy)
	if layer.Handle(context.Background(), msg) {
		t.Fatal("数字分身不可用且允许降级时应交回常规 agent 流程")
	}
	if len(text.contents) != 1 || text.contents[0] != "数字分身当前不可用（分身不在线，请打开本机助手并启用数字分身）。本次由通用助手处理，无法使用 UI 工具操作系统。" {
		t.Fatalf("降级提示不正确: %v", text.contents)
	}
	if got := msg.DelegationFallback(); got != "分身不在线，请打开本机助手并启用数字分身" {
		t.Fatalf("降级原因未写入元数据: %q", got)
	}
	if msg.Content != "帮我看下今天订单" {
		t.Fatalf("降级不应改写用户正文: %q", msg.Content)
	}
}

func TestHandleFallbackDisabledStillConsumes(t *testing.T) {
	exec := &fakeExecutor{err: messages.ErrTwinOffline}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	msg := directInput("hello", &messages.DigitalTwinPolicy{Enabled: true})
	if !layer.Handle(context.Background(), msg) {
		t.Fatal("未开启降级时数字分身不可用应提示并消费消息")
	}
	if len(text.contents) != 1 || text.contents[0] != "分身不在线，请打开本机助手并启用数字分身" {
		t.Fatalf("错误提示不正确: %v", text.contents)
	}
	if msg.DelegationFallback() != "" {
		t.Fatalf("未降级时不应写入降级原因: %q", msg.DelegationFallback())
	}
}

func TestHandleFallbackReasons(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{messages.ErrTwinOffline, "分身不在线，请打开本机助手并启用数字分身"},
		{messages.ErrTargetUnavailable, "当前没有在线数字分身，请先登录 Web 系统并开启分身模式"},
		{messages.ErrRunnerUnavailable, "数字分身服务暂时不可达，请稍后重试"},
		{messages.ErrRunnerOpenFailed, "数字分身页面打开失败，请稍后重试"},
		{messages.ErrRunnerCapacityExhausted, "数字分身当前并发已满，请稍后重试"},
		{messages.ErrRunnerReadyTimeout, "数字分身页面未就绪，登录态可能已失效"},
		{messages.ErrTokenUnavailable, "数字分身登录态获取失败，请稍后重试"},
	}
	for _, tc := range cases {
		exec := &fakeExecutor{err: tc.err}
		layer := New(exec, nil, &fakeTextSender{}, nil)
		msg := directInput("hello", &messages.DigitalTwinPolicy{Enabled: true, FallbackToAgent: true})
		if layer.Handle(context.Background(), msg) {
			t.Fatalf("%v 应降级为普通助手", tc.err)
		}
		if got := msg.DelegationFallback(); got != tc.want {
			t.Fatalf("%v 降级原因 = %q, 期望 %q", tc.err, got, tc.want)
		}
	}
}

func TestHandleNonUnavailableErrorsDoNotFallback(t *testing.T) {
	cases := []error{
		messages.ErrDelegationDisabled,
		messages.ErrExecutorModeUnsupported,
		messages.ErrIdentityInvalid,
	}
	for _, err := range cases {
		exec := &fakeExecutor{err: err}
		layer := New(exec, nil, &fakeTextSender{}, nil)
		msg := directInput("hello", &messages.DigitalTwinPolicy{Enabled: true, FallbackToAgent: true})
		if !layer.Handle(context.Background(), msg) {
			t.Fatalf("%v 不应降级为普通助手", err)
		}
		if msg.DelegationFallback() != "" {
			t.Fatalf("%v 不应写入降级原因: %q", err, msg.DelegationFallback())
		}
	}
}

func TestHandleScheduledTaskNeverFallsBack(t *testing.T) {
	exec := &fakeExecutor{err: messages.ErrTwinOffline}
	text := &fakeTextSender{}
	layer := New(exec, nil, text, nil)

	msg := directInput("每日汇总", &messages.DigitalTwinPolicy{Enabled: true, FallbackToAgent: true})
	msg.Metadata.SetValue(messages.MetaDataTaskID, "task-1")
	if !layer.Handle(context.Background(), msg) {
		t.Fatal("定时任务不应降级为普通助手")
	}
	if msg.DelegationFallback() != "" {
		t.Fatalf("定时任务不应写入降级原因: %q", msg.DelegationFallback())
	}
	if len(text.contents) != 1 || text.contents[0] != "分身不在线，请打开本机助手并启用数字分身" {
		t.Fatalf("定时任务错误提示不正确: %v", text.contents)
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
