package twinrunner

import "github.com/kinwyb/buibuiCodex/internal/common/messages"

// 与 internal/delegation 的错误映射保持一致，统一复用 messages 中的错误值，
// 保留原有名称兼容调用方与测试。
var (
	// ErrRunnerUnavailable 表示本机 runner 不可用或控制帧发送失败。
	ErrRunnerUnavailable = messages.ErrRunnerUnavailable
	// ErrRunnerOpenFailed 表示本机 runner 拒绝打开页面或执行器启动失败。
	ErrRunnerOpenFailed = messages.ErrRunnerOpenFailed
	// ErrRunnerCapacityExhausted 保留以兼容既有错误映射（本机 runner 无容量池）。
	ErrRunnerCapacityExhausted = messages.ErrRunnerCapacityExhausted
	// ErrRunnerReadyTimeout 表示等待页面执行器就绪超时。
	ErrRunnerReadyTimeout = messages.ErrRunnerReadyTimeout
	// ErrTokenUnavailable 表示无法获取服务端 runner 所需的页面登录 token。
	ErrTokenUnavailable = messages.ErrTokenUnavailable
	// ErrTwinOffline 表示无 Web 执行器，且本机与服务端 runner 都不可用。
	ErrTwinOffline = messages.ErrTwinOffline
)
