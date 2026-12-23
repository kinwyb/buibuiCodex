// Package logbook 把本机 app 的运行日志收集到内存环形缓冲，供界面「日志」页查看。
package logbook

import (
	"strings"
	"sync"
	"time"
)

// Entry 一条日志。
type Entry struct {
	Time  time.Time
	Level string // INFO / WARN / ERROR
	Text  string
}

// Book 有界内存日志缓冲，实现 io.Writer 接收标准 log 输出（slog 默认也会经 log 写入）。
type Book struct {
	mu       sync.Mutex
	entries  []Entry
	max      int
	onAppend func()
}

// New 创建最多保留 max 条日志的缓冲。
func New(max int) *Book {
	if max <= 0 {
		max = 500
	}
	return &Book{max: max}
}

// SetOnAppend 设置新日志写入后的回调，在写日志的 goroutine 中调用。
func (b *Book) SetOnAppend(fn func()) {
	b.mu.Lock()
	b.onAppend = fn
	b.mu.Unlock()
}

// Write 解析 log 包的一行或多行输出并追加到缓冲。
func (b *Book) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		level, text := splitLine(line)
		b.add(level, text)
	}
	return len(p), nil
}

// Entries 返回当前全部日志（时间正序）。
func (b *Book) Entries() []Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Entry(nil), b.entries...)
}

// Clear 清空日志。
func (b *Book) Clear() {
	b.mu.Lock()
	b.entries = nil
	b.mu.Unlock()
}

func (b *Book) add(level, text string) {
	b.mu.Lock()
	b.entries = append(b.entries, Entry{Time: time.Now(), Level: level, Text: text})
	if len(b.entries) > b.max {
		b.entries = append([]Entry(nil), b.entries[len(b.entries)-b.max:]...)
	}
	fn := b.onAppend
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// splitLine 去掉 log 默认的日期时间前缀并识别 slog 级别（INFO/WARN/ERROR/DEBUG）。
func splitLine(line string) (level, text string) {
	level = "INFO"
	if isLogTimePrefix(line) {
		line = line[20:]
	}
	for _, l := range []string{"INFO ", "WARN ", "ERROR ", "DEBUG "} {
		if strings.HasPrefix(line, l) {
			level = strings.TrimSpace(l)
			line = line[len(l):]
			break
		}
	}
	return level, line
}

// isLogTimePrefix 判断行首是否为 log 包默认的 "2006/01/02 15:04:05 " 前缀。
func isLogTimePrefix(s string) bool {
	if len(s) < 20 {
		return false
	}
	return s[4] == '/' && s[7] == '/' && s[10] == ' ' && s[13] == ':' && s[16] == ':' && s[19] == ' '
}
