package logbook

import (
	"testing"
)

func TestBookParsesLogLinesAndCapsEntries(t *testing.T) {
	b := New(3)
	if _, err := b.Write([]byte("2026/12/23 13:43:56 [AppServerManager] 启动 app-server\n")); err != nil {
		t.Fatal(err)
	}
	_, _ = b.Write([]byte("2026/12/23 13:53:06 INFO 数字分身页面已打开 viewerID=twin-1\n"))
	_, _ = b.Write([]byte("2026/12/23 13:53:07 WARN 打开失败 error=\"boom\"\n"))
	_, _ = b.Write([]byte("2026/12/23 13:53:08 ERROR 连接中断\n"))
	_, _ = b.Write([]byte("2026/12/23 13:53:09 INFO 最新一条\n"))

	entries := b.Entries()
	if len(entries) != 3 {
		t.Fatalf("应只保留最近 3 条，得到 %d 条: %+v", len(entries), entries)
	}
	if entries[0].Level != "WARN" || entries[0].Text != "打开失败 error=\"boom\"" {
		t.Fatalf("entry[0] = %+v", entries[0])
	}
	if entries[1].Level != "ERROR" || entries[1].Text != "连接中断" {
		t.Fatalf("entry[1] = %+v", entries[1])
	}
	if entries[2].Level != "INFO" || entries[2].Text != "最新一条" {
		t.Fatalf("entry[2] = %+v", entries[2])
	}
}

func TestBookPlainLineDefaultsToInfoAndClearNotifies(t *testing.T) {
	b := New(10)
	calls := 0
	b.SetOnAppend(func() { calls++ })
	_, _ = b.Write([]byte("2026/12/23 13:43:56 [AppServerManager] 正在启动 app-server\n"))
	entries := b.Entries()
	if len(entries) != 1 || entries[0].Level != "INFO" || entries[0].Text != "[AppServerManager] 正在启动 app-server" {
		t.Fatalf("entries = %+v", entries)
	}
	if calls != 1 {
		t.Fatalf("onAppend 调用次数 = %d", calls)
	}
	b.Clear()
	if len(b.Entries()) != 0 {
		t.Fatalf("Clear 后应为空: %+v", b.Entries())
	}
}
