// 本文件实现数字分身界面动作的审批门。
//
// 与 codex 自带的 exec/patch 审批不同：这里的审批对象是「页面桥返回的待执行命令」。
// ui_act 收到 pendingApproval 后不直接失败，而是通过本门发布一条 approval 事件并阻塞；
// 当前界面或数字分身的来源渠道确认后，ui_act 再带令牌重发命令。

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const defaultUIActionApprovalTTL = 5 * time.Minute

// UIActionApprover 界面动作审批能力；由 UIActionApprovalGate 实现，测试可注入假实现。
type UIActionApprover interface {
	// Wait 发布审批事件并阻塞等待用户决定，返回 accept / decline。
	Wait(ctx context.Context, channel, sessionID string, origin *messages.DelegationOrigin, pending *protocol.UIPendingApproval) (string, error)
}

type uiApprovalWaiter struct {
	sessionID string
	route     uiApprovalRoute
	ch        chan string
}

type uiApprovalRoute struct {
	channel   string
	accountID string
	chatID    string
	senderID  string
}

// UIActionApprovalGate 管理「界面动作审批」的等待与回传。
//
// 审批 ID 由本门生成（不占用上游 JSON-RPC 的请求号），因此 chat.approval
// 和来源渠道回执都需要先查这里；查到就消费，查不到再走原有流程。
type UIActionApprovalGate struct {
	bus     *common.MessageBus
	mu      sync.Mutex
	pending map[string]*uiApprovalWaiter
	seq     atomic.Int64
}

// NewUIActionApprovalGate 创建审批门；bus 用于把 approval 事件投递给当前界面或来源渠道。
func NewUIActionApprovalGate(messageBus *common.MessageBus) *UIActionApprovalGate {
	return &UIActionApprovalGate{
		bus:     messageBus,
		pending: make(map[string]*uiApprovalWaiter),
	}
}

// Wait 发布一条 approval 事件并等待用户表态。
func (g *UIActionApprovalGate) Wait(
	ctx context.Context,
	channel string,
	sessionID string,
	origin *messages.DelegationOrigin,
	pending *protocol.UIPendingApproval,
) (string, error) {
	if g == nil || g.bus == nil {
		return "", errors.New("界面审批能力未启用")
	}
	if pending == nil {
		return "", errors.New("缺少待审批的动作描述")
	}
	if sessionID == "" {
		return "", errors.New("界面审批缺少会话上下文")
	}

	id := fmt.Sprintf("ui-%d-%d", time.Now().UnixNano(), g.seq.Add(1))
	route := uiApprovalRoute{channel: channel}
	if origin != nil && origin.Channel != "" {
		route = uiApprovalRoute{
			channel:   origin.Channel,
			accountID: origin.AccountID,
			chatID:    origin.ChatID,
			senderID:  origin.SenderID,
		}
	}
	waiter := &uiApprovalWaiter{sessionID: sessionID, route: route, ch: make(chan string, 1)}
	g.mu.Lock()
	g.pending[id] = waiter
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.pending, id)
		g.mu.Unlock()
	}()

	var target any
	if len(pending.Target) > 0 {
		_ = json.Unmarshal(pending.Target, &target)
	}
	event := &messages.Event{
		EventID: id,
		Type:    messages.EventApproval,
		Sender: &messages.Sender{
			Session:   sessionID,
			Channel:   route.channel,
			AccountID: route.accountID,
			SenderID:  route.senderID,
			ChatID:    route.chatID,
		},
		Message: &messages.Message{
			Role:       messages.RoleSystem,
			Content:    pending.Title,
			ApprovalID: id,
			Approval: &messages.MessageApproval{
				Method: "uiActApproval",
				Reason: pending.Summary,
				UIAction: &messages.MessageApprovalUIAction{
					ActionID: pending.ActionID,
					View:     pending.View,
					Title:    pending.Title,
					Summary:  pending.Summary,
					Danger:   pending.Danger,
					Target:   target,
				},
			},
		},
		Timestamp: time.Now(),
	}
	if err := g.bus.PushEvent(ctx, event); err != nil {
		return "", fmt.Errorf("发送审批请求失败: %w", err)
	}

	ttl := defaultUIActionApprovalTTL
	if pending.ExpiresAt > 0 {
		ttl = time.Until(time.UnixMilli(pending.ExpiresAt))
		if ttl <= 0 {
			return "", errors.New("审批已过期，操作未执行")
		}
	}
	timer := time.NewTimer(ttl)
	defer timer.Stop()

	select {
	case decision := <-waiter.ch:
		return decision, nil
	case <-timer.C:
		g.publishResolved(sessionID, route, id)
		return "", errors.New("审批超时，操作未执行")
	case <-ctx.Done():
		g.publishResolved(sessionID, route, id)
		return "", ctx.Err()
	}
}

// publishResolved 在审批超时 / 本轮中断时通知当前界面或来源渠道审批已失效。
// 用独立 context：调用方的 ctx 此时可能已经取消，不能拿它继续发布事件。
func (g *UIActionApprovalGate) publishResolved(sessionID string, route uiApprovalRoute, id string) {
	if g == nil || g.bus == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = g.bus.PushEvent(ctx, &messages.Event{
		EventID: id,
		Type:    messages.EventRequestResolved,
		Sender: &messages.Sender{
			Session:   sessionID,
			Channel:   route.channel,
			AccountID: route.accountID,
			SenderID:  route.senderID,
			ChatID:    route.chatID,
		},
		Timestamp: time.Now(),
	})
}

// Resolve 把 chat.approval 的决定交给等待中的界面动作。
//
// handled=false 表示这条审批不属于界面动作，调用方应继续交给原有 Approver。
// 会话不一致时 handled=true 并返回错误，避免把 A 会话的审批误送到 B 会话。
func (g *UIActionApprovalGate) Resolve(
	sessionID string,
	approvalID any,
	decision string,
) (bool, error) {
	if g == nil {
		return false, nil
	}
	id := fmt.Sprint(approvalID)
	g.mu.Lock()
	waiter := g.pending[id]
	g.mu.Unlock()
	if waiter == nil {
		return false, nil
	}
	if waiter.sessionID != sessionID {
		return true, errors.New("审批与当前会话不一致")
	}
	if err := g.deliverDecision(waiter, decision); err != nil {
		return true, err
	}
	return true, nil
}

// ResolveUIApproval 处理来源渠道回调的审批决定。
func (g *UIActionApprovalGate) ResolveUIApproval(
	channel string,
	chatID string,
	senderID string,
	approvalID any,
	decision string,
) (bool, error) {
	if g == nil {
		return false, nil
	}
	id := fmt.Sprint(approvalID)
	g.mu.Lock()
	waiter := g.pending[id]
	g.mu.Unlock()
	if waiter == nil || waiter.route.chatID == "" {
		return false, nil
	}
	senderMatches := waiter.route.senderID == "" || waiter.route.senderID == senderID
	if waiter.route.channel != channel || waiter.route.chatID != chatID || !senderMatches {
		return true, errors.New("审批与来源会话不一致")
	}
	if err := g.deliverDecision(waiter, decision); err != nil {
		return true, err
	}
	return true, nil
}

// HandleSyncInput 处理来源渠道回传的同步输入事件（界面动作审批回执）。
// 该入口使新通道层可以通过总线同步回调认领审批，与旧通道的 ResolveUIApproval 等价。
func (g *UIActionApprovalGate) HandleSyncInput(_ context.Context, event *messages.InputEvent) (*messages.InputEventResult, error) {
	if event == nil {
		return nil, nil
	}
	result := &messages.InputEventResult{
		InputEventID: event.InputEventID,
		ApprovalID:   event.ApprovalID,
	}
	if event.EventType != messages.InputEventTypeApproval || event.Sender == nil {
		return result, nil
	}
	decision := event.ApprovalResult
	if decision == "" {
		if event.ApprovalDecision {
			decision = string(messages.ApprovalAccept)
		} else {
			decision = string(messages.ApprovalReject)
		}
	}
	handled, err := g.ResolveUIApproval(
		event.Sender.Channel, event.Sender.ChatID, event.Sender.SenderID, event.ApprovalID, decision)
	if err != nil {
		return result, err
	}
	result.ApprovalRecived = handled
	return result, nil
}

func (g *UIActionApprovalGate) deliverDecision(waiter *uiApprovalWaiter, decision string) error {
	if decision != "accept" && decision != "decline" {
		return fmt.Errorf("非法审批决定: %s", decision)
	}
	select {
	case waiter.ch <- decision:
	default:
		// 已有决定在缓冲里，重复回传直接忽略
	}
	return nil
}
