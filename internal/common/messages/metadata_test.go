package messages

import (
	"encoding/json"
	"testing"
)

func TestMetaDataJSONRoundTrip(t *testing.T) {
	meta := NewMetaData()
	meta.SetRequestID("req-1")
	meta.SetThreadID("th-1")
	meta.SetNoHistory(true)
	meta.SetLocale("en-US")
	meta.SetTaskID("task-1")
	meta.SetValue("codex_thread_id", "th-1")
	meta.SetValue("codex_token_total", 100)

	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var decoded MetaData
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if decoded.RequestID() != "req-1" || decoded.ThreadID() != "th-1" || !decoded.NoHistory() ||
		decoded.Locale() != "en-US" || decoded.TaskID() != "task-1" ||
		decoded.GetString("codex_thread_id") != "th-1" || decoded.GetInt("codex_token_total") != 100 {
		t.Fatalf("往返结果不符: %+v raw=%s", decoded, raw)
	}
}

func TestMetaDataCloneIndependent(t *testing.T) {
	meta := NewMetaData()
	meta.SetThreadID("th-1")
	meta.SetValue("a", 1)

	clone := meta.Clone()
	clone.SetThreadID("th-2")
	clone.SetValue("a", 2)

	if meta.ThreadID() != "th-1" || meta.GetInt("a") != 1 {
		t.Fatalf("克隆后修改不应影响原对象: %+v", meta)
	}
	if clone.ThreadID() != "th-2" || clone.GetInt("a") != 2 {
		t.Fatalf("克隆对象修改未生效: %+v", clone)
	}
}
