package core

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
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
		decision, waitErr := gate.Wait(ctx, "ws", "ws_u1_twin_v1", nil, &protocol.UIPendingApproval{
			View:     "V0386_V0387_V0388",
			ActionID: "delete",
			Title:    "删除打样单",
			Summary:  "删除打样单「A001」",
			Danger:   true,
			Token:    "token-1",
		})
		done <- outcome{decision: decision, err: waitErr}
	}()

	waitCtx, waitCancel := context.WithTimeout(ctx, time.Second)
	event, ok := sub.Consume(waitCtx)
	waitCancel()
	if !ok {
		t.Fatal("等待审批事件超时")
	}
	if event == nil || event.Type != messages.EventApproval || event.Message == nil {
		t.Fatalf("应发布 approval 事件，实际 %+v", event)
	}
	id := fmt.Sprint(event.Message.ApprovalID)
	if id == "" {
		t.Fatal("审批事件缺少 approval.id")
	}
	if event.SessionID() != "ws_u1_twin_v1" {
		t.Fatalf("审批事件会话错误: %s", event.SessionID())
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
		decision, waitErr := gate.Wait(ctx, "ws", "ws_u1_twin_v1", origin, &protocol.UIPendingApproval{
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

	waitCtx, waitCancel := context.WithTimeout(ctx, time.Second)
	event, ok := sub.Consume(waitCtx)
	waitCancel()
	if !ok {
		t.Fatal("等待审批事件超时")
	}
	if event.Sender.Channel != origin.Channel || event.Sender.ChatID != origin.ChatID || event.Sender.SenderID != origin.SenderID {
		t.Fatalf("审批事件应投递到来源渠道: %+v", event)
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

func TestUIActionApprovalGateHandleSyncInput(t *testing.T) {
	messageBus := common.NewMessageBus(16)
	gate := NewUIActionApprovalGate(messageBus)
	if err := messageBus.RegisterSyncInput(gate.HandleSyncInput); err != nil {
		t.Fatalf("注册审批入口失败: %v", err)
	}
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
		decision, waitErr := gate.Wait(ctx, "ws", "ws_u1_twin_v1", origin, &protocol.UIPendingApproval{
			ActionID: "delete",
			Title:    "删除打样单",
			Summary:  "删除打样单「A001」",
		})
		if waitErr != nil {
			done <- waitErr.Error()
			return
		}
		done <- decision
	}()

	waitCtx, waitCancel := context.WithTimeout(ctx, time.Second)
	event, ok := sub.Consume(waitCtx)
	waitCancel()
	if !ok || event == nil {
		t.Fatal("等待审批事件超时")
	}
	id := event.Message.ApprovalID
	result, err := messageBus.SyncInput(context.Background(), &messages.InputEvent{
		InputEventID:     "evt-1",
		EventType:        messages.InputEventTypeApproval,
		Sender:           &messages.Sender{Channel: origin.Channel, AccountID: origin.AccountID, ChatID: origin.ChatID, SenderID: origin.SenderID},
		ApprovalID:       id,
		ApprovalDecision: true,
	})
	if err != nil {
		t.Fatalf("SyncInput 失败: %v", err)
	}
	if result == nil || !result.ApprovalRecived || fmt.Sprint(result.ApprovalID) != fmt.Sprint(id) {
		t.Fatalf("审批入口返回不符: %+v", result)
	}
	select {
	case decision := <-done:
		if decision != "accept" {
			t.Fatalf("审批决定应为 accept，实际 %s", decision)
		}
	case <-time.After(time.Second):
		t.Fatal("审批等待未被同步入口唤醒")
	}
}
