package twinrunner

import (
	"context"
	"log/slog"
)

// ChainRunner 按「本机优先、服务端兜底」组合两个 runner：
// 本机 local-agent 在线且启用数字分身时走本机；否则（或本机拉起失败）走服务端 twin-runner。
// server 为空表示未配置服务端兜底，此时行为与只有本机 runner 一致。
type ChainRunner struct {
	local  LocalRunner
	server LocalRunner
	logger *slog.Logger
}

// NewChainRunner 组合本机 runner 与服务端 twin-runner 兜底。
func NewChainRunner(local, server LocalRunner, logger *slog.Logger) *ChainRunner {
	if logger == nil {
		logger = slog.Default()
	}
	return &ChainRunner{local: local, server: server, logger: logger}
}

// Available 本机 runner 可用，或已配置服务端 twin-runner 兜底。
func (r *ChainRunner) Available(userID string) bool {
	if r.local != nil && r.local.Available(userID) {
		return true
	}
	return r.server != nil
}

// LocalAgentID 只取本机 agent：服务端兜底不影响 agent 选择。
func (r *ChainRunner) LocalAgentID(userID string) string {
	if r.local == nil {
		return ""
	}
	return r.local.LocalAgentID(userID)
}

// Open 本机可用时先让本机起页面；本机不可用或拉起失败时退回服务端 runner。
func (r *ChainRunner) Open(ctx context.Context, userID, mode string) error {
	if r.local != nil && r.local.Available(userID) {
		err := r.local.Open(ctx, userID, mode)
		if err == nil {
			return nil
		}
		if r.server == nil {
			return err
		}
		r.logger.Warn("local twin runner open failed, fall back to server runner",
			"userID", userID, "error", err)
	}
	if r.server != nil {
		return r.server.Open(ctx, userID, mode)
	}
	return ErrTwinOffline
}

// Close 关闭两边页面（各自幂等），避免不确定页面归属时残留。
func (r *ChainRunner) Close(ctx context.Context, userID, reason string) error {
	var firstErr error
	if r.local != nil {
		if err := r.local.Close(ctx, userID, reason); err != nil {
			firstErr = err
		}
	}
	if r.server != nil {
		if err := r.server.Close(ctx, userID, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Sessions 优先本机页面（恢复场景复用本机页面），本机没有时再看服务端 runner。
func (r *ChainRunner) Sessions(ctx context.Context, userID string) ([]SessionInfo, error) {
	if r.local != nil && r.local.Available(userID) {
		sessions, err := r.local.Sessions(ctx, userID)
		if err == nil && hasRunnerSession(sessions, userID) {
			return sessions, nil
		}
	}
	if r.server != nil {
		return r.server.Sessions(ctx, userID)
	}
	return nil, nil
}

// SetActive 上报服务端 runner 任务活动；本机 runner 无此概念。
func (r *ChainRunner) SetActive(ctx context.Context, userID string, active bool) error {
	reporter, ok := r.server.(activityReporter)
	if !ok {
		return nil
	}
	return reporter.SetActive(ctx, userID, active)
}
