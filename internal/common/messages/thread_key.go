package messages

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// ThreadKey 返回该来源在指定执行器会话下的线程作用域键。
// 来源为空时退化为会话级（与会话自身 thread 的作用域一致）。
func (o *DelegationOrigin) ThreadKey(sessionID string) string {
	if o == nil {
		return sessionID
	}
	raw := strings.Join([]string{sessionID, o.Channel, o.AccountID, o.ChatID, o.SenderID}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return "delegation:" + hex.EncodeToString(sum[:16])
}

// ThreadKey 返回本轮对话的线程作用域键：普通消息用会话本身，数字分身委派按来源派生。
// thread 选取/保存与按线程取消必须使用同一个键。
func ThreadKey(sessionID string, input *InputMessage) string {
	if input == nil || input.Delegation == nil {
		return sessionID
	}
	return input.Delegation.Origin.ThreadKey(sessionID)
}
