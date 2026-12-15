package config

import "encoding/json"

// RestartOnlyDigest 返回除热更新字段外的运行配置指纹。
// 指纹相同表示本次激活不需要重启业务服务。
func RestartOnlyDigest(cfg *RuntimeConfig) ([]byte, error) {
	return json.Marshal(restartOnlyView(cfg))
}

// HotOnlyDigest 返回可热更新字段的指纹，用于判断激活时是否需要重新下发。
func HotOnlyDigest(cfg *RuntimeConfig) ([]byte, error) {
	return json.Marshal(hotOnlyView(cfg))
}

// RestartOnlyDigest 先按配置表的存储结构规范化再比较，避免 nil、空 map 和
// 默认指针在 revision payload 与字段表往返后形成假差异。
func (s *Service) RestartOnlyDigest(cfg *RuntimeConfig) ([]byte, error) {
	canonical, err := s.canonicalRuntime(cfg)
	if err != nil {
		return nil, err
	}
	return RestartOnlyDigest(canonical)
}

// HotOnlyDigest 与 RestartOnlyDigest 使用同一份规范化结果。
func (s *Service) HotOnlyDigest(cfg *RuntimeConfig) ([]byte, error) {
	canonical, err := s.canonicalRuntime(cfg)
	if err != nil {
		return nil, err
	}
	return HotOnlyDigest(canonical)
}

func (s *Service) canonicalRuntime(cfg *RuntimeConfig) (*RuntimeConfig, error) {
	tables, err := runtimeToTables(cfg, s.key)
	if err != nil {
		return nil, err
	}
	runtime, err := tablesToRuntime(tables, s.key, s.workspace)
	if err != nil {
		return nil, err
	}
	if runtime.WebSocket != nil {
		runtime.WebSocket.SetDefaults()
	}
	if runtime.McpServer != nil {
		runtime.McpServer.SetDefaults()
	}
	if runtime.TwinRunner != nil {
		runtime.TwinRunner.SetDefaults()
	}
	return runtime, nil
}

type restartOnlyRuntime struct {
	ManagerConfig
	Channels   *ChannelsConfig   `json:"channels"`
	WebSocket  *WebSocketConfig  `json:"websocket"`
	TwinRunner *TwinRunnerConfig `json:"twin_runner"`
	McpServer  *MCPServerConfig  `json:"mcp_server"`
}

func restartOnlyView(cfg *RuntimeConfig) restartOnlyRuntime {
	view := restartOnlyRuntime{}
	if cfg == nil {
		return view
	}
	view.ManagerConfig = cfg.ManagerConfig
	view.WebSocket = cfg.WebSocket
	view.TwinRunner = cfg.TwinRunner
	if cfg.McpServer != nil {
		server := *cfg.McpServer
		server.UserMap = nil
		view.McpServer = &server
	}
	view.Channels = restartOnlyChannels(cfg.Channels)
	return view
}

func restartOnlyChannels(channels *ChannelsConfig) *ChannelsConfig {
	if channels == nil {
		return nil
	}
	cloned := *channels
	cloned.ThreadBindings = nil
	if channels.WxCom == nil {
		return &cloned
	}
	wxcom := *channels.WxCom
	if channels.WxCom.Accounts != nil {
		wxcom.Accounts = make(map[string]WxComAccountConfig, len(channels.WxCom.Accounts))
		for id, account := range channels.WxCom.Accounts {
			account.DigitalTwin = nil
			wxcom.Accounts[id] = account
		}
	}
	cloned.WxCom = &wxcom
	return &cloned
}

type hotOnlyRuntime struct {
	Delegation       *DelegationConfig             `json:"delegation"`
	ThreadBindings   []ThreadBindingConfig         `json:"thread_bindings"`
	WxComDigitalTwin map[string]*DigitalTwinConfig `json:"wxcom_digital_twin"`
	MCPUserMap       map[string]string             `json:"mcp_user_map"`
}

func hotOnlyView(cfg *RuntimeConfig) hotOnlyRuntime {
	view := hotOnlyRuntime{}
	if cfg == nil {
		return view
	}
	view.Delegation = cfg.Delegation
	if cfg.Channels != nil {
		view.ThreadBindings = cfg.Channels.ThreadBindings
		if cfg.Channels.WxCom != nil {
			view.WxComDigitalTwin = make(map[string]*DigitalTwinConfig, len(cfg.Channels.WxCom.Accounts))
			for id, account := range cfg.Channels.WxCom.Accounts {
				view.WxComDigitalTwin[id] = account.DigitalTwin
			}
		}
	}
	if cfg.McpServer != nil {
		view.MCPUserMap = cfg.McpServer.UserMap
	}
	return view
}
