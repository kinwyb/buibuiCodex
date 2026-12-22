package bridge

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestAcceptChannel(t *testing.T) {
	b := New(Options{Channel: "ws"})
	if !b.accept("ws") {
		t.Fatal("应接受 ws 渠道")
	}
	if b.accept("wxcom") {
		t.Fatal("默认不应转发其他渠道")
	}

	all := New(Options{Channel: "ws", ForwardAll: true})
	if !all.accept("wxcom") {
		t.Fatal("开启 ForwardAll 后应接受任意渠道")
	}
}

func TestConvertMessageCompleted(t *testing.T) {
	b := New(Options{Channel: "ws"})
	ev := &messages.Event{EventID: "e1", ReqID: "r1", Type: messages.EventMessageCompleted, ChunkIndex: 5, Message: &messages.Message{
		Role:    messages.RoleAssistant,
		Content: "完成",
	}, Sender: &messages.Sender{Session: "s1", Channel: "ws"}}
	env := b.convert(ev)
	if env.Kind != protocol.KindAgent || env.Type != string(messages.EventMessageCompleted) {
		t.Fatalf("信封类型不符合预期: %s/%s", env.Kind, env.Type)
	}
	if env.SessionID != "s1" || env.ReqID != "r1" || env.Chunk != 5 {
		t.Fatalf("信封会话字段不符合预期: %+v", env)
	}
	if env.EventID != "e1" {
		t.Fatalf("信封应透传事件实体标识，实际 %q", env.EventID)
	}
	var data protocol.AgentData
	if err := env.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	if data.Content != "完成" || data.Role != "assistant" || data.Event != string(messages.EventMessageCompleted) {
		t.Fatalf("载荷不符合预期: %+v", data)
	}
	if data.Delta {
		t.Fatal("completed 必须是全量快照，Delta 应为 false，否则前端不会覆盖收敛")
	}
}

func TestConvertIncludesDelegationSource(t *testing.T) {
	b := New(Options{Channel: "ws"})
	env := b.convert(&messages.Event{Type: messages.EventUserMessageCompleted, Message: &messages.Message{
		Role:    messages.RoleUser,
		Content: "查询订单",
		Media: []messages.Media{{
			Type:     messages.MediaTypeImage,
			Base64:   "iVBORw0KGgo=",
			MimeType: "image/png",
		}},
	}, Delegation: &messages.DelegationContext{
		Origin: &messages.DelegationOrigin{Channel: "wxcom:work", AccountID: "bot-1"},
	}, Sender: &messages.Sender{Session: "ws_u1_twin_viewer-a", Channel: "ws"}})
	var data protocol.AgentData
	if err := env.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	if data.Source == nil || data.Source.Channel != "wxcom:work" || data.Source.AccountID != "bot-1" {
		t.Fatalf("来源字段不符合预期: %+v", data.Source)
	}
	if len(data.Media) != 1 || data.Media[0].Base64 != "iVBORw0KGgo=" || data.Media[0].MimeType != "image/png" {
		t.Fatalf("分身用户消息图片应透传到前端: %+v", data.Media)
	}
}

func TestConvertError(t *testing.T) {
	b := New(Options{Channel: "ws"})
	env := b.convert(&messages.Event{Type: messages.EventError, Message: &messages.Message{Role: messages.RoleSystem, Content: "失败：超时"}, Sender: &messages.Sender{Session: "s1", Channel: "ws"}})
	var data protocol.AgentData
	if err := env.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	if data.Error == nil || data.Error.Message != "失败：超时" {
		t.Fatalf("错误信息不符合预期: %+v", data.Error)
	}
}

func TestConvertApproval(t *testing.T) {
	b := New(Options{Channel: "ws"})
	env := b.convert(&messages.Event{Type: messages.EventApproval, Message: &messages.Message{
		Role:       messages.RoleAssistant,
		Content:    "是否允许执行",
		ApprovalID: "ap-1",
		Approval: &messages.MessageApproval{
			Method:   "item/commandExecution/requestApproval",
			Reason:   "执行部署脚本",
			Commands: []string{"sh", "deploy.sh"},
			Cwd:      "/workspace",
			UIAction: &messages.MessageApprovalUIAction{
				ActionID: "act-1",
				View:     "V1",
				Title:    "删除",
				Summary:  "删除记录",
				Danger:   true,
			},
		},
	}, Sender: &messages.Sender{Session: "s1", Channel: "ws"}})
	var data protocol.AgentData
	if err := env.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	approval := data.Approval
	if approval == nil || approval.ID != "ap-1" || approval.Content != "是否允许执行" ||
		approval.Method != "item/commandExecution/requestApproval" || approval.Reason != "执行部署脚本" ||
		len(approval.Commands) != 2 || approval.Cwd != "/workspace" ||
		approval.UIAction == nil || approval.UIAction.ActionID != "act-1" || !approval.UIAction.Danger {
		t.Fatalf("审批信息不符合预期: %+v", approval)
	}
}

func TestConvertDeltaFlag(t *testing.T) {
	b := New(Options{Channel: "ws"})
	env := b.convert(&messages.Event{Type: messages.EventMessageDelta, Message: &messages.Message{Role: messages.RoleAssistant, Content: "片段", IsDetla: true}, Sender: &messages.Sender{Session: "s1", Channel: "ws"}})
	var data protocol.AgentData
	if err := env.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	if !data.Delta {
		t.Fatal("增量事件应标记 Delta")
	}
}

// 同一 item 的多次更新必须共享 eventID：
// 前端按它归并，就不必依赖「先 start 后 completed」的到达顺序。
func TestConvertKeepsEventIDAcrossLifecycle(t *testing.T) {
	b := New(Options{Channel: "ws"})
	for _, typ := range []messages.EventType{
		messages.EventMessageStart,
		messages.EventMessageDelta,
		messages.EventMessageCompleted,
	} {
		env := b.convert(&messages.Event{EventID: "item-1", ReqID: "r1", Type: typ, Sender: &messages.Sender{Session: "s1", Channel: "ws"}})
		if env.EventID != "item-1" {
			t.Fatalf("%s 帧的 eventID 丢失: %q", typ, env.EventID)
		}
	}

	// 系统类事件没有实体标识时应留空，而不是填个假值
	env := b.convert(&messages.Event{ReqID: "r1", Type: messages.EventFinished, Sender: &messages.Sender{Session: "s1", Channel: "ws"}})
	if env.EventID != "" {
		t.Fatalf("无实体的事件不应带 eventID，实际 %q", env.EventID)
	}
}

// token 用完统计必须作为独立载荷透出：它是状态而不是文本，
// Delta 恒为 false，前端只更新用量面板、不碰正文。
func TestConvertTokenUsage(t *testing.T) {
	b := New(Options{Channel: "ws"})
	env := b.convert(&messages.Event{EventID: "tu_1", ReqID: "r1", Type: messages.EventTokenUsage, Message: &messages.Message{Role: messages.RoleAssistant}, Usage: &messages.TokenUsage{
		Total:              messages.TokenDetail{TotalTokens: 900, InputTokens: 700, OutputTokens: 200},
		Last:               messages.TokenDetail{TotalTokens: 120, InputTokens: 100, OutputTokens: 20},
		ModelContextWindow: 200000,
	}, Sender: &messages.Sender{Session: "s1", Channel: "ws"}})

	var data protocol.AgentData
	if err := env.DecodeData(&data); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	if data.Event != string(messages.EventTokenUsage) {
		t.Fatalf("载荷事件类型不符: %q", data.Event)
	}
	if data.Delta {
		t.Fatal("token_usage 不属于增量，Delta 应为 false")
	}
	if data.Content != "" {
		t.Fatalf("token_usage 不应携带正文: %q", data.Content)
	}
	if data.Usage == nil {
		t.Fatal("缺少 usage 载荷")
	}
	if data.Usage.Total.TotalTokens != 900 || data.Usage.Last.TotalTokens != 120 {
		t.Fatalf("用量数据不符: %+v", data.Usage)
	}
	if data.Usage.ModelContextWindow != 200000 {
		t.Fatalf("上下文窗口不符: %d", data.Usage.ModelContextWindow)
	}
	if protocol.IsDelta(protocol.KindAgent, string(messages.EventTokenUsage)) {
		t.Fatal("token_usage 不应被当作可丢弃的增量帧")
	}
}
