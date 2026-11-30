package config

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/core/db"
)

func TestTablesToRuntimeLoadsUnifiedUserMaps(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	tables := &db.ConfigTables{
		Runtime:   &db.ConfigRuntime{},
		MCPServer: &db.ConfigMCPServer{Name: "buibui"},
		UserMappings: []db.ConfigUserMapping{{
			Type:   UserMappingTypeMCP,
			Scope:  UserMappingScopeMCPServer,
			Source: "mcp-ext",
			Target: "mcp-web",
		}, {
			Type:   UserMappingTypeDigitalTwin,
			Scope:  "main-bot",
			Source: "wx-user",
			Target: "web-user",
		}},
		Channels: []db.ConfigChannel{{
			Channel: "wxcom",
			Enabled: true,
		}},
		ChannelAccounts: []db.ConfigChannelAccount{{
			Channel:   "wxcom",
			AccountID: "main-bot",
			Enabled:   true,
		}},
		ChannelDigitalTwins: []db.ConfigChannelDigitalTwin{{
			Channel:   "wxcom",
			AccountID: "main-bot",
			Enabled:   true,
		}},
	}

	runtime, err := tablesToRuntime(tables, key, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(runtime.UserMappings) != 2 ||
		runtime.McpServer.UserMap["mcp-ext"] != "mcp-web" ||
		runtime.Channels.WxCom.Accounts["main-bot"].DigitalTwin.UserMap["wx-user"] != "web-user" {
		t.Fatalf("unified user mappings were not loaded: %+v", runtime.UserMappings)
	}
}

func TestNormalizeUserMappingsAppliesUnifiedTable(t *testing.T) {
	cfg := &RuntimeConfig{
		Workspace: t.TempDir(),
		McpServer: &MCPServerConfig{Name: "buibui"},
		Channels: &ChannelsConfig{
			WxCom: &WxComChannelConfig{
				Enabled: true,
				Accounts: map[string]WxComAccountConfig{
					"main-bot": {Enabled: true},
				},
			},
		},
		UserMappings: []UserMappingConfig{
			{Type: UserMappingTypeMCP, Source: "mcp-ext", Target: "mcp-web"},
			{Type: UserMappingTypeDigitalTwin, Scope: "main-bot", Source: "wx-user", Target: "web-user"},
		},
	}
	if err := cfg.normalizeUserMappings(); err != nil {
		t.Fatal(err)
	}
	if cfg.McpServer.UserMap["mcp-ext"] != "mcp-web" ||
		cfg.Channels.WxCom.Accounts["main-bot"].DigitalTwin.UserMap["wx-user"] != "web-user" {
		t.Fatalf("unified mappings were not applied: %+v", cfg.UserMappings)
	}
}
