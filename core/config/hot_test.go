package config

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRestartOnlyDigestIgnoresHotFields(t *testing.T) {
	base := validRuntimeConfig("/tmp/workspace")
	base.McpServer = &MCPServerConfig{
		Name:    "buibui",
		UserMap: map[string]string{"wx-1": "Emp001"},
	}
	next := cloneRuntimeConfig(t, base)
	next.Delegation.Enabled = false
	next.Channels.ThreadBindings[0].Priority = 9
	account := next.Channels.WxCom.Accounts["work"]
	account.DigitalTwin = &DigitalTwinConfig{
		Enabled: true,
		Mode:    DigitalTwinModeAction,
		UserMap: map[string]string{"wx-1": "Emp002"},
	}
	next.Channels.WxCom.Accounts["work"] = account
	next.McpServer.UserMap = map[string]string{"wx-1": "Emp002"}
	next.UserMappings = []UserMappingConfig{{
		Type:   UserMappingTypeMCP,
		Scope:  UserMappingScopeMCPServer,
		Source: "wx-1",
		Target: "Emp002",
	}}

	before, err := RestartOnlyDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	after, err := RestartOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("hot-only changes affected restart digest\nbefore=%s\nafter=%s", before, after)
	}
}

func TestRestartOnlyDigestDetectsRestartFields(t *testing.T) {
	base := validRuntimeConfig("/tmp/workspace")
	cases := map[string]func(*RuntimeConfig){
		"agent model": func(cfg *RuntimeConfig) {
			cfg.Agents[0].Model = "gpt-5-mini"
		},
		"provider secret": func(cfg *RuntimeConfig) {
			cfg.Providers["openai"].APIKey = "sk-new"
		},
		"channel secret": func(cfg *RuntimeConfig) {
			account := cfg.Channels.WxCom.Accounts["work"]
			account.Secret = "wx-new"
			cfg.Channels.WxCom.Accounts["work"] = account
		},
		"websocket port": func(cfg *RuntimeConfig) {
			cfg.WebSocket.Port = 9000
		},
		"twin runner": func(cfg *RuntimeConfig) {
			cfg.TwinRunner = &TwinRunnerConfig{
				Enabled:               true,
				BaseURL:               "http://127.0.0.1:8770",
				Secret:                "runner-secret",
				ReadyTimeoutSeconds:   10,
				IdleCloseMinutes:      10,
				RequestTimeoutSeconds: 15,
			}
		},
	}
	baseDigest, err := RestartOnlyDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			next := cloneRuntimeConfig(t, base)
			mutate(next)
			nextDigest, err := RestartOnlyDigest(next)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(baseDigest, nextDigest) {
				t.Fatal("restart-only change was ignored")
			}
		})
	}
}

func TestHotOnlyDigestDetectsHotFields(t *testing.T) {
	base := validRuntimeConfig("/tmp/workspace")
	baseDigest, err := HotOnlyDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	next := cloneRuntimeConfig(t, base)
	next.Delegation.Enabled = false
	next.Channels.ThreadBindings[0].TargetAgent = "review"
	nextDigest, err := HotOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(baseDigest, nextDigest) {
		t.Fatal("hot change was ignored")
	}

	restartChange := cloneRuntimeConfig(t, base)
	restartChange.Agents[0].Model = "gpt-5-mini"
	restartDigest, err := HotOnlyDigest(restartChange)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(baseDigest, restartDigest) {
		t.Fatal("restart-only change affected hot digest")
	}

	twinChange := cloneRuntimeConfig(t, base)
	twinChange.TwinRunner = &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "runner-secret",
		ReadyTimeoutSeconds:   10,
		IdleCloseMinutes:      10,
		RequestTimeoutSeconds: 15,
	}
	twinHotDigest, err := HotOnlyDigest(twinChange)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(baseDigest, twinHotDigest) {
		t.Fatal("twin_runner change affected hot digest")
	}
	baseRestartDigest, err := RestartOnlyDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	twinRestartDigest, err := RestartOnlyDigest(twinChange)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(baseRestartDigest, twinRestartDigest) {
		t.Fatal("twin_runner change was ignored by restart digest")
	}
}

func TestServiceRestartOnlyDigestUsesStorageNormalizedConfig(t *testing.T) {
	backend := openTestService(t)
	base := validRuntimeConfig(backend.workspace)
	base.WebSocket = &WebSocketConfig{Enabled: true, DefaultAgent: "main"}
	base.McpServer = &MCPServerConfig{Name: "buibui"}

	next := cloneRuntimeConfig(t, base)
	account := next.Channels.WxCom.Accounts["work"]
	account.DigitalTwin = &DigitalTwinConfig{
		Enabled: true,
		Mode:    DigitalTwinModeAction,
		UserMap: map[string]string{"wx-1": "Emp002"},
	}
	next.Channels.WxCom.Accounts["work"] = account

	before, err := backend.service.RestartOnlyDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	after, err := backend.service.RestartOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("digital twin change affected normalized restart digest\nbefore=%s\nafter=%s", before, after)
	}

	next.Agents[0].Model = "gpt-5-mini"
	after, err = backend.service.RestartOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, after) {
		t.Fatal("agent model change was ignored by normalized restart digest")
	}
}

func TestServiceRestartOnlyDigestAppliesRuntimeDefaults(t *testing.T) {
	backend := openTestService(t)
	base := validRuntimeConfig(backend.workspace)
	base.WebSocket = &WebSocketConfig{Enabled: true, DefaultAgent: "main"}
	base.McpServer = nil
	base.TwinRunner = nil

	next := cloneRuntimeConfig(t, base)
	next.TwinRunner = &TwinRunnerConfig{}
	account := next.Channels.WxCom.Accounts["work"]
	account.DigitalTwin = &DigitalTwinConfig{
		Enabled: true,
		Mode:    DigitalTwinModeAction,
		UserMap: map[string]string{"wx-1": "Emp002"},
	}
	next.Channels.WxCom.Accounts["work"] = account
	next.Delegation.Enabled = false
	next.WebSocket = &WebSocketConfig{
		Enabled:      true,
		Port:         8765,
		Host:         "0.0.0.0",
		Path:         "/ws",
		DefaultAgent: "main",
	}
	next.McpServer = &MCPServerConfig{Name: "buibui", Port: 9090}

	before, err := backend.service.RestartOnlyDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	after, err := backend.service.RestartOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("runtime defaults affected restart digest\nbefore=%s\nafter=%s", before, after)
	}

	next.WebSocket.Port = 9000
	after, err = backend.service.RestartOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, after) {
		t.Fatal("websocket port change was ignored after default normalization")
	}

	next.TwinRunner.Enabled = true
	next.TwinRunner.BaseURL = "http://127.0.0.1:8770"
	next.TwinRunner.Secret = "runner-secret"
	after, err = backend.service.RestartOnlyDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, after) {
		t.Fatal("twin_runner change was ignored after default normalization")
	}
}

func cloneRuntimeConfig(t *testing.T, cfg *RuntimeConfig) *RuntimeConfig {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var cloned RuntimeConfig
	if err := json.Unmarshal(data, &cloned); err != nil {
		t.Fatal(err)
	}
	cloned.Workspace = cfg.Workspace
	return &cloned
}
