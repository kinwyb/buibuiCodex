package twinrunner

import "github.com/kinwyb/buibuiCodex/internal/common/messages"

// 与 internal/delegation 的错误映射保持一致，统一复用 messages 中的错误值，
// 保留原有名称兼容调用方与测试。
var (
	// ErrRunnerUnavailable 表示 runner 不可达、超时或返回 5xx/非法响应。
	ErrRunnerUnavailable = messages.ErrRunnerUnavailable
	// ErrRunnerOpenFailed 表示 runner 拒绝请求或导航失败。
	ErrRunnerOpenFailed = messages.ErrRunnerOpenFailed
	// ErrRunnerCapacityExhausted 表示 runner 页面数达到 max_pages 上限。
	ErrRunnerCapacityExhausted = messages.ErrRunnerCapacityExhausted
	// ErrRunnerReadyTimeout 表示等待页面执行器就绪超时。
	ErrRunnerReadyTimeout = messages.ErrRunnerReadyTimeout
	// ErrTokenUnavailable 表示无法获取可用的登录 token。
	ErrTokenUnavailable = messages.ErrTokenUnavailable
)
