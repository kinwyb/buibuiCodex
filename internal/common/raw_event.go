package common

import "time"

// RawEvent 是具体 agent 实现收到的原始协议事件。
//
// 与业务事件不同，RawEvent 只用于 turn_events 原始落库，不发布到消息总线；
// 字段语义与旧版 db.TurnEvent 保持一致：TurnID 是首次问答的逻辑 turn ID，
// RunTurnID 是本次实际执行的 turn ID。
type RawEvent struct {
	ThreadID  string
	TurnID    string
	RunTurnID string
	// SessionID 是产生该事件的会话，用于按会话串行落库；未知 turn 的事件可能为空。
	SessionID string
	Type      string
	Method    string
	RawData   string
	// ItemID 是 item 生命周期事件（item/started、item/completed）的 item ID，
	// 用于生成与旧链路一致的稳定事件 ID。
	ItemID    string
	Timestamp time.Time
}

// RawEventHandler 接收 agent 原始协议事件。
type RawEventHandler func(*RawEvent)
