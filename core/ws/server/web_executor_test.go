package server

import (
	"context"
	"errors"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
)

func TestWebExecutorDelegatesToActiveExecutor(t *testing.T) {
	s := executorTestServer(t)
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, conn)
	_ = sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})
	sub, err := s.opts.Bus.SubscribeInput()
	if err != nil {
		t.Fatalf("订阅入站消息失败: %v", err)
	}
	defer sub.Close()
	ctx := context.Background()

	result, err := s.Delegate(ctx, types.DelegationRequest{
		UserID:    "u1",
		Executor:  types.ExecutorWeb,
		Content:   "查询今天的订单",
		Media:     []types.Media{{Type: types.MediaTypeFile, URL: "/tmp/orders.xlsx"}},
		AgentName: "codex",
		Origin: types.DelegationOrigin{
			Channel:   "wxcom:bot",
			AccountID: "bot",
			ChatID:    "wx-u1",
			SenderID:  "wx-u1",
			MessageID: "msg-1",
		},
	})
	if err != nil {
		t.Fatalf("委派失败: %v", err)
	}
	if result == nil || result.TaskID == "" || result.SessionID != "ws_u1_twin_viewer-a" {
		t.Fatalf("委派结果不符合预期: %+v", result)
	}
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("应直接发布一条 InputMessage")
	}
	if msg.ID != result.TaskID || msg.Session != result.SessionID || msg.Channel != "ws" {
		t.Fatalf("任务会话或渠道不正确: %+v", msg)
	}
	if msg.AccountID != "u1" || msg.SenderID != "u1" || msg.ChatID != "twin_viewer-a" {
		t.Fatalf("任务身份字段不正确: %+v", msg)
	}
	if len(msg.Media) != 1 || msg.Media[0].URL != "/tmp/orders.xlsx" {
		t.Fatalf("任务应保留归一化媒体: %+v", msg.Media)
	}
	if len(msg.Skills) != 1 || msg.Skills[0].Name != digitalTwinResponseSkillName ||
		msg.Skills[0].Path != digitalTwinResponseSkillPath || !msg.Skills[0].Enabled {
		t.Fatalf("分身任务应固定加载回复技能: %+v", msg.Skills)
	}
	if msg.Delegation == nil || msg.Delegation.TargetID != "viewer-a" ||
		msg.Delegation.Executor != types.ExecutorWeb || msg.Delegation.Mode != types.DelegationModeRead {
		t.Fatalf("任务缺少受信任委派上下文: %+v", msg.Delegation)
	}
	if msg.Delegation.Origin.Channel != "wxcom:bot" || msg.Delegation.Origin.MessageID != "msg-1" {
		t.Fatalf("任务来源不正确: %+v", msg.Delegation.Origin)
	}
}

func TestWebExecutorDelegatesActionMode(t *testing.T) {
	s := executorTestServer(t)
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, conn)
	_ = sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "action",
		UIReady:       true,
		BridgeVersion: 1,
	})
	sub, err := s.opts.Bus.SubscribeInput()
	if err != nil {
		t.Fatalf("订阅入站消息失败: %v", err)
	}
	defer sub.Close()

	result, err := s.Delegate(context.Background(), types.DelegationRequest{
		UserID:   "u1",
		Executor: types.ExecutorWeb,
		Mode:     types.DelegationModeAction,
		Content:  "提交订单",
		Origin:   types.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	})
	if err != nil {
		t.Fatalf("委派 action 任务失败: %v", err)
	}
	msg, ok := sub.Consume(context.Background())
	if !ok || msg == nil {
		t.Fatal("应发布 action 委派消息")
	}
	if msg.ID != result.TaskID || msg.Delegation == nil ||
		msg.Delegation.Mode != types.DelegationModeAction {
		t.Fatalf("委派上下文应保留 action 模式: %+v", msg.Delegation)
	}
}

func TestWebExecutorRejectsActionModeForReadExecutor(t *testing.T) {
	s := executorTestServer(t)
	conn := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, conn)
	_ = sendExecutorReady(t, conn, protocol.ExecutorReadyData{
		TargetID:      "viewer-a",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})

	_, err := s.Delegate(context.Background(), types.DelegationRequest{
		UserID:   "u1",
		Executor: types.ExecutorWeb,
		Mode:     types.DelegationModeAction,
		Content:  "提交订单",
		Origin:   types.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	})
	if !errors.Is(err, delegation.ErrExecutorModeUnsupported) {
		t.Fatalf("只读执行器应拒绝 action 任务，实际 %v", err)
	}
	if got := s.opts.Bus.InboundCount(); got != 0 {
		t.Fatalf("拒绝后不应发布任务，实际队列长度 %d", got)
	}
}

func TestWebExecutorRejectsMissingTarget(t *testing.T) {
	s := executorTestServer(t)
	req := types.DelegationRequest{
		UserID:   "u1",
		Executor: types.ExecutorWeb,
		Content:  "查询订单",
		Origin:   types.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	}
	if _, err := s.Delegate(context.Background(), req); !errors.Is(err, delegation.ErrTargetUnavailable) {
		t.Fatalf("无在线执行器应返回 ErrTargetUnavailable，实际 %v", err)
	}
	if got := s.opts.Bus.InboundCount(); got != 0 {
		t.Fatalf("无在线执行器时不应发布 InputMessage，实际队列长度 %d", got)
	}
}
