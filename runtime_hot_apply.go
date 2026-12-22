package main

import (
	"bytes"
	"context"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/core/adminapi"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws"
	"github.com/kinwyb/buibuiCodex/internal/channel"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/mcp"
)

type runtimeHotApplier struct {
	mu sync.Mutex

	runningRevision uint64
	restartDigest   []byte
	hotDigest       []byte
	service         *config.Service

	wsServer       *ws.Server
	channelManager *channel.Manager
	mcpServer      *mcp.Mcp
}

func newRuntimeHotApplier(
	runningRevision uint64,
	restartDigest []byte,
	hotDigest []byte,
	service *config.Service,
	wsServer *ws.Server,
	channelManager *channel.Manager,
	mcpServer *mcp.Mcp,
) *runtimeHotApplier {
	return &runtimeHotApplier{
		runningRevision: runningRevision,
		restartDigest:   restartDigest,
		hotDigest:       hotDigest,
		service:         service,
		wsServer:        wsServer,
		channelManager:  channelManager,
		mcpServer:       mcpServer,
	}
}

// ApplyActivation 应用数字分身开关、会话绑定和用户映射；其余字段仍等待重启。
func (h *runtimeHotApplier) ApplyActivation(
	ctx context.Context,
	revisionID uint64,
	cfg *config.RuntimeConfig,
) adminapi.HotApplyResult {
	h.mu.Lock()
	defer h.mu.Unlock()

	result := adminapi.HotApplyResult{RunningRevision: h.runningRevision}
	nextRestart, err := h.service.RestartOnlyDigest(cfg)
	if err != nil {
		slog.Error("build restart config digest failed", "revision", revisionID, "error", err)
		result.PendingRestart = true
		return result
	}
	result.PendingRestart = !bytes.Equal(h.restartDigest, nextRestart)

	nextHot, err := h.service.HotOnlyDigest(cfg)
	if err != nil {
		slog.Error("build hot config digest failed", "revision", revisionID, "error", err)
		result.PendingRestart = true
		return result
	}
	if bytes.Equal(h.hotDigest, nextHot) {
		h.advance(revisionID, &result)
		return result
	}

	if err := h.apply(cfg); err != nil {
		slog.Error("apply hot config failed", "revision", revisionID, "error", err)
		result.PendingRestart = true
		return result
	}
	h.hotDigest = nextHot
	result.Applied = true
	h.advance(revisionID, &result)
	return result
}

func (h *runtimeHotApplier) apply(cfg *config.RuntimeConfig) error {
	if h.wsServer != nil {
		h.wsServer.SetDelegationEnabled(cfg.Delegation.IsEnabled())
	}
	if h.channelManager != nil {
		var bindings []config.ThreadBindingConfig
		if cfg.Channels != nil {
			bindings = cfg.Channels.ThreadBindings
		}
		h.channelManager.ReplaceThreadBindings(channelThreadBindingsFromCore(bindings))
		if err := h.applyDigitalTwin(cfg); err != nil {
			return err
		}
	}
	if h.mcpServer != nil && cfg.McpServer != nil {
		h.mcpServer.SetUserMap(cfg.McpServer.UserMap)
	}
	return nil
}

func (h *runtimeHotApplier) applyDigitalTwin(cfg *config.RuntimeConfig) error {
	if cfg.Channels == nil || cfg.Channels.WxCom == nil || !cfg.Channels.WxCom.Enabled {
		return nil
	}
	var firstErr error
	for accountID, account := range cfg.Channels.WxCom.Accounts {
		if !account.Enabled {
			continue
		}
		channelName := string(wxcom.WxCom)
		if accountID != "" {
			channelName += ":" + accountID
		}
		policy := digitalTwinPolicy(account)
		if err := h.channelManager.ApplyDigitalTwinPolicy(channelName, policy); err != nil {
			if firstErr == nil {
				firstErr = err
				continue
			}
			slog.Warn("apply digital twin policy failed", "channel", channelName, "error", err)
		}
	}
	return firstErr
}

func digitalTwinPolicy(account config.WxComAccountConfig) messages.DigitalTwinPolicy {
	policy := messages.DigitalTwinPolicy{}
	if account.DigitalTwin == nil {
		return policy
	}
	policy.Enabled = account.DigitalTwin.Enabled
	policy.Mode = messages.DelegationMode(account.DigitalTwin.ModeOrDefault())
	policy.PrivateChatOnly = account.DigitalTwin.PrivateChatOnlyEnabled()
	policy.AllowedSenders = append([]string(nil), account.DigitalTwin.AllowedSenders...)
	if account.DigitalTwin.UserMap != nil {
		policy.UserMap = make(map[string]string, len(account.DigitalTwin.UserMap))
		for source, target := range account.DigitalTwin.UserMap {
			policy.UserMap[source] = target
		}
	}
	return policy
}

func (h *runtimeHotApplier) advance(revisionID uint64, result *adminapi.HotApplyResult) {
	if !result.PendingRestart {
		h.runningRevision = revisionID
		result.RunningRevision = revisionID
	}
}
