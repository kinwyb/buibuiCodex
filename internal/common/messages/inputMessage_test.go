package messages

import "testing"

func TestSenderSessionIDIncludesSender(t *testing.T) {
	base := Sender{
		Channel:   "wxcom",
		AccountID: "bot-1",
		ChatID:    "group-1",
	}

	alice := base
	alice.SenderID = "alice"
	if got := alice.SessionID(); got != "wxcom_bot-1_group-1_alice" {
		t.Fatalf("sessionID 应包含发送者: %s", got)
	}

	bob := base
	bob.SenderID = "bob"
	if alice.SessionID() == bob.SessionID() {
		t.Fatal("同一群聊的不同发送者必须生成不同 sessionID")
	}
}

func TestSenderSessionIDWithoutSenderKeepsOldFormat(t *testing.T) {
	msg := &Sender{
		Channel:   "wxcom",
		AccountID: "bot-1",
		ChatID:    "group-1",
	}
	if got := msg.SessionID(); got != "wxcom_bot-1_group-1" {
		t.Fatalf("SenderID 为空时应保持原格式: %s", got)
	}
}

func TestSenderSessionIDOmitsDuplicatePrivateSender(t *testing.T) {
	msg := &Sender{
		Channel:   "wxcom",
		AccountID: "bot-1",
		ChatID:    "alice",
		SenderID:  "alice",
	}
	if got := msg.SessionID(); got != "wxcom_bot-1_alice" {
		t.Fatalf("私聊不应重复拼接 SenderID: %s", got)
	}
}

func TestSenderSessionIDKeepsExplicitSession(t *testing.T) {
	msg := &Sender{
		Session:   "ws_user_chat",
		Channel:   "ws",
		AccountID: "user",
		ChatID:    "chat",
		SenderID:  "user",
	}
	if got := msg.SessionID(); got != "ws_user_chat" {
		t.Fatalf("显式 Session 不应被重写: %s", got)
	}
}

func TestInputMessageThreadIDFromMetadata(t *testing.T) {
	meta := NewMetaData()
	meta.SetThreadID(" t-1 ")
	msg := &InputMessage{Metadata: meta}
	if got := msg.ThreadID(); got != "t-1" {
		t.Fatalf("应读取并清理 metadata 中的 threadID，实际 %q", got)
	}

	var nilMsg *InputMessage
	if got := nilMsg.ThreadID(); got != "" {
		t.Fatalf("nil 消息应返回空 threadID，实际 %q", got)
	}
	if got := (&InputMessage{}).ThreadID(); got != "" {
		t.Fatalf("nil Metadata 应返回空 threadID，实际 %q", got)
	}
}
