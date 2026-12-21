package messages

import "time"

// LogMessage 日志消息（用于系统日志输出）
type LogMessage struct {
	ID        string    `json:"id"`
	Level     string    `json:"level"` // "debug", "info", "warn", "error"
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
	Source    string    `json:"source"` // 来源组件
}

// LogEvent levels
const (
	LogLevelDebug = "debug"
	LogLevelInfo  = "info"
	LogLevelWarn  = "warn"
	LogLevelError = "error"
)
