package config

// ThreadBindingConfig 会话绑定配置
type ThreadBindingConfig struct {
	SessionKey    string `json:"session_key"`    // 来源会话标识 Channel:ChatID（如 "wxcom:chat123"）
	TargetChannel string `json:"target_channel"` // 目标通道名称（如 "wxcom:work"）
	TargetAgent   string `json:"target_agent"`   // 可选：指定 agent
	Priority      int    `json:"priority"`       // 优先级
}
