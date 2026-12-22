package messages

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEventTerminalStaysInternal(t *testing.T) {
	raw, err := json.Marshal(Event{Type: EventError, Terminal: true})
	if err != nil {
		t.Fatalf("序列化事件失败: %v", err)
	}
	if strings.Contains(string(raw), "Terminal") || strings.Contains(string(raw), "terminal") {
		t.Fatalf("Terminal 不应进入事件 JSON: %s", raw)
	}
}

func TestEventSessionIDFromSender(t *testing.T) {
	event := &Event{Sender: &Sender{Channel: "ws", AccountID: "web", ChatID: "c1", SenderID: "c1"}}
	if got := event.SessionID(); got != "ws_web_c1" {
		t.Fatalf("事件会话ID不符: %q", got)
	}
	var nilEvent *Event
	if nilEvent.SessionID() != "" {
		t.Fatal("nil 事件应返回空会话ID")
	}
	if (&Event{}).SessionID() != "" {
		t.Fatal("缺少 Sender 时应返回空会话ID")
	}
}
