package twinrunner

import "errors"

var (
	// ErrRunnerUnavailable 表示 runner 不可达、超时或返回 5xx/非法响应。
	ErrRunnerUnavailable = errors.New("twin runner unavailable")
	// ErrRunnerOpenFailed 表示 runner 拒绝请求或导航失败。
	ErrRunnerOpenFailed = errors.New("twin runner open failed")
	// ErrRunnerCapacityExhausted 表示 runner 页面数达到 max_pages 上限。
	ErrRunnerCapacityExhausted = errors.New("twin runner capacity exhausted")
	// ErrRunnerReadyTimeout 表示等待页面执行器就绪超时。
	ErrRunnerReadyTimeout = errors.New("twin runner ready timeout")
	// ErrTokenUnavailable 表示无法获取可用的登录 token。
	ErrTokenUnavailable = errors.New("twin runner token unavailable")
)
