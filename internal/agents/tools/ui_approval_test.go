package tools

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestUIActionApprovalGateResolve(t *testing.T) {
	messageBus := common.NewMessageBus(16)
	gate := NewUIActionApprovalGate(messageBus)
	sub, err := messageBus.SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	type outcome struct {
		decision string
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		decision, waitErr := gate.Wait(ctx, "ws", "ws_u1_twin_v1", nil, &UIPendingApproval{
			View:     "V0386_V0387_V0388",
			ActionID: "delete",
			Title:    "删除打样单",
			Summary:  "删除打样单「A001」",
			Danger:   true,
			Token:    "token-1",
		})
		done <- outcome{decision: decision, err: waitErr}
	}()

	event, ok := sub.Consume(ctx)
	if !ok || event == nil {
		t.Fatal("等待审批事件超时")
	}
	if event.Type != messages.EventApproval || event.Message == nil || event.Message.Approval == nil {
		t.Fatalf("应发布 approval 事件，实际 %+v", event)
	}
	if event.Message.Approval.Method != "uiActApproval" {
		t.Fatalf("审批事件应携带 uiActApproval 方法，实际 %+v", event.Message.Approval)
	}
	id := fmt.Sprint(event.Message.ApprovalID)
	if id == "" {
		t.Fatal("审批事件缺少 approval.id")
	}
	if event.Sender == nil || event.Sender.Session != "ws_u1_twin_v1" {
		t.Fatalf("审批事件会话错误: %+v", event.Sender)
	}

	// 跨会话的审批必须被拒绝，不能把决定送到别的会话
	if handled, resolveErr := gate.Resolve("ws_u1_twin_other", id, "accept"); !handled || resolveErr == nil {
		t.Fatalf("跨会话审批应 handled=true 且报错，实际 handled=%v err=%v", handled, resolveErr)
	}
	// 未知审批交给原有 Approver
	if handled, resolveErr := gate.Resolve("ws_u1_twin_v1", "unknown", "accept"); handled || resolveErr != nil {
		t.Fatalf("未知审批应 handled=false，实际 handled=%v err=%v", handled, resolveErr)
	}
	if handled, resolveErr := gate.Resolve("ws_u1_twin_v1", id, "accept"); !handled || resolveErr != nil {
		t.Fatalf("本会话审批应成功，实际 handled=%v err=%v", handled, resolveErr)
	}

	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("等待审批应成功，实际 %v", result.err)
		}
		if result.decision != "accept" {
			t.Fatalf("审批决定应为 accept，实际 %s", result.decision)
		}
	case <-time.After(time.Second):
		t.Fatal("审批等待未被唤醒")
	}
}

func TestUIActionApprovalGateRoutesDelegatedApprovalToOrigin(t *testing.T) {
	messageBus := common.NewMessageBus(16)
	gate := NewUIActionApprovalGate(messageBus)
	sub, err := messageBus.SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	origin := &messages.DelegationOrigin{
		Channel:   "wxcom:work",
		AccountID: "bot-1",
		ChatID:    "wx-u1",
		SenderID:  "wx-u1",
	}
	done := make(chan string, 1)
	go func() {
		decision, waitErr := gate.Wait(ctx, "ws", "ws_u1_twin_v1", origin, &UIPendingApproval{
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
	if !ok || event == nil {
		t.Fatal("等待审批事件超时")
	}
	if event.Sender == nil ||
		event.Sender.Channel != origin.Channel ||
		event.Sender.ChatID != origin.ChatID ||
		event.Sender.SenderID != origin.SenderID {
		t.Fatalf("审批事件应投递到来源渠道: %+v", event.Sender)
	}
	id := fmt.Sprint(event.Message.ApprovalID)
	if handled, resolveErr := gate.ResolveUIApproval(origin.Channel, "other-chat", origin.SenderID, id, "accept"); !handled || resolveErr == nil {
		t.Fatalf("非来源会话回执应被拒绝: handled=%v err=%v", handled, resolveErr)
	}
	if handled, resolveErr := gate.ResolveUIApproval(origin.Channel, origin.ChatID, origin.SenderID, id, "accept"); !handled || resolveErr != nil {
		t.Fatalf("来源会话回执应成功: handled=%v err=%v", handled, resolveErr)
	}
	select {
	case decision := <-done:
		if decision != "accept" {
			t.Fatalf("审批决定应为 accept，实际 %s", decision)
		}
	case <-time.After(time.Second):
		t.Fatal("审批等待未被来源渠道唤醒")
	}
}

func TestUIActionApprovalGateResolvedEventKeepsSession(t *testing.T) {
	messageBus := common.NewMessageBus(16)
	gate := NewUIActionApprovalGate(messageBus)
	sub, err := messageBus.SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, waitErr := gate.Wait(ctx, "ws", "ws_u1_twin_v1", nil, &UIPendingApproval{
			ActionID: "delete",
			Title:    "删除打样单",
		})
		done <- waitErr
	}()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer waitCancel()
	approval, ok := sub.Consume(waitCtx)
	if !ok || approval == nil || approval.Message == nil {
		t.Fatal("等待审批事件超时")
	}
	approvalID := fmt.Sprint(approval.Message.ApprovalID)

	cancel()
	resolved, ok := sub.Consume(waitCtx)
	if !ok || resolved == nil {
		t.Fatal("等待审批失效事件超时")
	}
	if resolved.Type != messages.EventRequestResolved || resolved.EventID != approvalID {
		t.Fatalf("应发布 request_resolved 事件，实际 %+v", resolved)
	}
	if resolved.Sender == nil || resolved.Sender.Session != "ws_u1_twin_v1" ||
		resolved.Sender.Channel != "ws" {
		t.Fatalf("失效事件应保留会话与渠道上下文: %+v", resolved.Sender)
	}
	select {
	case waitErr := <-done:
		if waitErr == nil {
			t.Fatal("本轮取消时审批应返回错误")
		}
	case <-time.After(time.Second):
		t.Fatal("审批等待未被取消唤醒")
	}
}
