package messages

import (
	"fmt"
	"strings"
	"uuid"
)

// ChatType 归一化后的会话类型。
type ChatType string

const (
	// ChatTypeDirect 单聊。
	ChatTypeDirect ChatType = "direct"
	// ChatTypeGroup 群聊。
	ChatTypeGroup ChatType = "group"
)

type Sender struct {
	Session   string   `json:"session"`
	Channel   string   `json:"channel"`             // 来源渠道
	AccountID string   `json:"account_id"`          // 账号ID（用于多账号场景）
	SenderID  string   `json:"sender_id"`           // 发送者ID
	ChatID    string   `json:"chat_id"`             // 聊天ID
	ChatType  ChatType `json:"chat_type,omitempty"` // 归一化会话类型
}

// SessionID 返回逻辑会话标识。
//
// 未显式指定 Session 时，由 channel/account/chat 和 SenderID 组成，
// 确保同一群聊中的不同发送者拥有独立会话。私聊的 ChatID 已经等于
// SenderID，此时不再重复拼接，以兼容旧的私聊会话数据。
func (s *Sender) SessionID() string {
	if s.Session == "" {
		sessionID := fmt.Sprintf("%s_%s_%s", s.Channel, s.AccountID, s.ChatID)
		if s.SenderID != "" && s.SenderID != s.ChatID {
			sessionID += "_" + s.SenderID
		}
		sessionID = strings.Trim(strings.TrimSpace(sessionID), "_")
		if sessionID == "" {
			sessionID = uuid.NewV4().String()
		}
		s.Session = sessionID
	}
	return s.Session
}
