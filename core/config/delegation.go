package config

// DelegationConfig 数字分身总开关。
type DelegationConfig struct {
	Enabled bool `json:"enabled"`
}

// IsEnabled 返回数字分身总开关是否启用。
func (c *DelegationConfig) IsEnabled() bool {
	return c != nil && c.Enabled
}
