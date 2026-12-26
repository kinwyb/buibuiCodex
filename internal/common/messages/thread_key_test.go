package messages

import "testing"

func TestThreadKeyScopesOrigin(t *testing.T) {
	base := &DelegationOrigin{Channel: "wxcom:work", AccountID: "bot_1", ChatID: "chat-1", SenderID: "u1"}

	if got := ThreadKey("ws_u1_twin", nil); got != "ws_u1_twin" {
		t.Fatalf("普通消息应退化为会话级 threadKey: %q", got)
	}
	var nilOrigin *DelegationOrigin
	if got := nilOrigin.ThreadKey("ws_u1_twin"); got != "ws_u1_twin" {
		t.Fatalf("空来源应退化为会话级 threadKey: %q", got)
	}

	keyA := base.ThreadKey("ws_u1_twin")
	if keyA == "" || keyA == "ws_u1_twin" {
		t.Fatalf("委派消息应有独立的 threadKey: %q", keyA)
	}
	if again := base.ThreadKey("ws_u1_twin"); again != keyA {
		t.Fatalf("同来源 threadKey 应稳定: %q != %q", again, keyA)
	}
	if keyB := base.ThreadKey("ws_u1_twin2"); keyB == keyA {
		t.Fatalf("不同执行器会话应得到不同 threadKey: %q", keyB)
	}

	input := &InputMessage{Delegation: &DelegationContext{Origin: base}}
	if got := ThreadKey("ws_u1_twin", input); got != keyA {
		t.Fatalf("ThreadKey 应与来源派生一致: %q != %q", got, keyA)
	}

	variants := []DelegationOrigin{
		{Channel: "wxcom:other", AccountID: "bot_1", ChatID: "chat-1", SenderID: "u1"},
		{Channel: "wxcom:work", AccountID: "bot_2", ChatID: "chat-1", SenderID: "u1"},
		{Channel: "wxcom:work", AccountID: "bot_1", ChatID: "chat-2", SenderID: "u1"},
		{Channel: "wxcom:work", AccountID: "bot_1", ChatID: "chat-1", SenderID: "u2"},
	}
	for i, v := range variants {
		if key := v.ThreadKey("ws_u1_twin"); key == keyA {
			t.Fatalf("variants[%d] 应得到不同 threadKey: %+v", i, v)
		}
	}
}
