package messages

import (
	"encoding/json"
	"testing"
)

func TestDelegationContextJSONRoundTrip(t *testing.T) {
	in := DelegationContext{
		TaskID:   "task-1",
		Executor: ExecutorWeb,
		TargetID: "tab-7",
		Mode:     DelegationModeRead,
		Origin: &DelegationOrigin{
			Channel:   "wxcom:bot-main",
			AccountID: "bot-main",
			ChatID:    "wx-user",
			SenderID:  "wx-user",
			MessageID: "msg-1",
		},
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("序列化委派上下文失败: %v", err)
	}
	var out DelegationContext
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("反序列化委派上下文失败: %v", err)
	}
	if out.TaskID != in.TaskID || out.Executor != ExecutorWeb || out.TargetID != in.TargetID || out.Mode != DelegationModeRead {
		t.Fatalf("委派上下文往返后不一致: %+v", out)
	}
	if out.Origin == nil || *out.Origin != *in.Origin {
		t.Fatalf("委派来源往返后不一致: %+v", out.Origin)
	}
}

func TestDelegationModeValid(t *testing.T) {
	if !DelegationModeRead.Valid() || !DelegationModeAction.Valid() {
		t.Fatal("read/action 应为合法委派模式")
	}
	if DelegationMode("admin").Valid() {
		t.Fatal("未知委派模式不应通过校验")
	}
}
