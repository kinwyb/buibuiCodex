package config

import "time"

const (
	DefaultTwinRunnerReadyTimeoutSeconds   = 10
	DefaultTwinRunnerRequestTimeoutSeconds = 15
	DefaultTwinRunnerIdleCloseSeconds      = 600
)

// TwinRunnerConfig 数字分身本机 runner 的超时配置。
//
// 页面由用户机器上的 local-agent 按需启动，不再有服务器侧 runner 的监听地址、
// 共享 secret 与页面 token 签发；服务端只负责通过 /ws/agent 连接下发控制帧。
type TwinRunnerConfig struct {
	ReadyTimeoutSeconds   int `json:"ready_timeout_seconds"`
	RequestTimeoutSeconds int `json:"request_timeout_seconds"`
	IdleCloseSeconds      int `json:"idle_close_seconds"`
}

// SetDefaults 填充未配置的时长默认值。
func (c *TwinRunnerConfig) SetDefaults() {
	if c == nil {
		return
	}
	if c.ReadyTimeoutSeconds <= 0 {
		c.ReadyTimeoutSeconds = DefaultTwinRunnerReadyTimeoutSeconds
	}
	if c.RequestTimeoutSeconds <= 0 {
		c.RequestTimeoutSeconds = DefaultTwinRunnerRequestTimeoutSeconds
	}
	if c.IdleCloseSeconds <= 0 {
		c.IdleCloseSeconds = DefaultTwinRunnerIdleCloseSeconds
	}
}

// ReadyTimeout 返回等待页面执行器就绪的超时时间。
func (c *TwinRunnerConfig) ReadyTimeout() time.Duration {
	if c == nil || c.ReadyTimeoutSeconds <= 0 {
		return DefaultTwinRunnerReadyTimeoutSeconds * time.Second
	}
	return time.Duration(c.ReadyTimeoutSeconds) * time.Second
}

// RequestTimeout 返回下发本机 runner 控制帧的超时时间。
func (c *TwinRunnerConfig) RequestTimeout() time.Duration {
	if c == nil || c.RequestTimeoutSeconds <= 0 {
		return DefaultTwinRunnerRequestTimeoutSeconds * time.Second
	}
	return time.Duration(c.RequestTimeoutSeconds) * time.Second
}

// IdleClose 返回任务结束后关闭本机页面的空闲时长。
func (c *TwinRunnerConfig) IdleClose() time.Duration {
	if c == nil || c.IdleCloseSeconds <= 0 {
		return DefaultTwinRunnerIdleCloseSeconds * time.Second
	}
	return time.Duration(c.IdleCloseSeconds) * time.Second
}
