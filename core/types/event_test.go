package types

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
