package config

import "time"

const (
	DefaultTwinRunnerReadyTimeoutSeconds   = 10
	DefaultTwinRunnerIdleCloseMinutes      = 10
	DefaultTwinRunnerRequestTimeoutSeconds = 15
)

// TwinRunnerConfig 服务器端数字分身 runner 配置。
type TwinRunnerConfig struct {
	Enabled               bool   `json:"enabled"`
	BaseURL               string `json:"base_url"`
	Secret                string `json:"secret"`
	ReadyTimeoutSeconds   int    `json:"ready_timeout_seconds"`
	IdleCloseMinutes      int    `json:"idle_close_minutes"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
}

// SetDefaults 填充未配置的时长默认值。
func (c *TwinRunnerConfig) SetDefaults() {
	if c == nil {
		return
	}
	if c.ReadyTimeoutSeconds <= 0 {
		c.ReadyTimeoutSeconds = DefaultTwinRunnerReadyTimeoutSeconds
	}
	if c.IdleCloseMinutes <= 0 {
		c.IdleCloseMinutes = DefaultTwinRunnerIdleCloseMinutes
	}
	if c.RequestTimeoutSeconds <= 0 {
		c.RequestTimeoutSeconds = DefaultTwinRunnerRequestTimeoutSeconds
	}
}

// IsEnabled 返回是否启用数字分身 runner。
func (c *TwinRunnerConfig) IsEnabled() bool {
	return c != nil && c.Enabled
}

// ReadyTimeout 返回等待页面执行器就绪的超时时间。
func (c *TwinRunnerConfig) ReadyTimeout() time.Duration {
	if c == nil || c.ReadyTimeoutSeconds <= 0 {
		return DefaultTwinRunnerReadyTimeoutSeconds * time.Second
	}
	return time.Duration(c.ReadyTimeoutSeconds) * time.Second
}

// IdleClose 返回任务结束后的页面空闲关闭时间。
func (c *TwinRunnerConfig) IdleClose() time.Duration {
	if c == nil || c.IdleCloseMinutes <= 0 {
		return DefaultTwinRunnerIdleCloseMinutes * time.Minute
	}
	return time.Duration(c.IdleCloseMinutes) * time.Minute
}

// RequestTimeout 返回调用 runner HTTP 接口的超时时间。
func (c *TwinRunnerConfig) RequestTimeout() time.Duration {
	if c == nil || c.RequestTimeoutSeconds <= 0 {
		return DefaultTwinRunnerRequestTimeoutSeconds * time.Second
	}
	return time.Duration(c.RequestTimeoutSeconds) * time.Second
}
