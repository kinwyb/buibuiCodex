package config

import "time"

const (
	DefaultTwinRunnerReadyTimeoutSeconds   = 10
	DefaultTwinRunnerRequestTimeoutSeconds = 15
	DefaultTwinRunnerIdleCloseSeconds      = 600
)

// TwinRunnerConfig 数字分身页面 runner 配置。
//
// 页面优先由用户机器上的 local-agent 启动（/ws/agent 控制帧）；
// 本机不在线或未启用数字分身时，由服务端 twin-runner 兜底（HTTP 控制面 + 服务端签发 token）。
type TwinRunnerConfig struct {
	Enabled               bool   `json:"enabled"`
	BaseURL               string `json:"base_url"`
	Secret                string `json:"secret"`
	ReadyTimeoutSeconds   int    `json:"ready_timeout_seconds"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
	IdleCloseSeconds      int    `json:"idle_close_seconds"`
}

// IsEnabled 返回是否启用服务端 twin-runner 兜底。
func (c *TwinRunnerConfig) IsEnabled() bool {
	return c != nil && c.Enabled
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

// RequestTimeout 返回调用 runner 控制面的超时时间。
func (c *TwinRunnerConfig) RequestTimeout() time.Duration {
	if c == nil || c.RequestTimeoutSeconds <= 0 {
		return DefaultTwinRunnerRequestTimeoutSeconds * time.Second
	}
	return time.Duration(c.RequestTimeoutSeconds) * time.Second
}

// IdleClose 返回任务结束后关闭 runner 页面的空闲时长。
func (c *TwinRunnerConfig) IdleClose() time.Duration {
	if c == nil || c.IdleCloseSeconds <= 0 {
		return DefaultTwinRunnerIdleCloseSeconds * time.Second
	}
	return time.Duration(c.IdleCloseSeconds) * time.Second
}
