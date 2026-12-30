package twinrunner

import (
	"context"
	"fmt"
	"strings"
)

// ServerRunner 是服务端 twin-runner 的 LocalRunner 适配：
// 通过 HTTP 控制面让无头浏览器为本用户打开页面，页面 token 由服务端 TokenProvider 签发。
// 只在 local-agent 不在线或未启用数字分身时由 ChainRunner 兜底使用。
type ServerRunner struct {
	client *Client
	tokens TokenProvider
}

// NewServerRunner 创建服务端 twin-runner 适配器。
func NewServerRunner(client *Client, tokens TokenProvider) *ServerRunner {
	return &ServerRunner{client: client, tokens: tokens}
}

// Available 服务端 twin-runner 已配置即视为可用，可达性由 Open 的 HTTP 错误体现。
func (r *ServerRunner) Available(string) bool {
	return r != nil && r.client != nil
}

// LocalAgentID 服务端 runner 不提供本机 agent。
func (r *ServerRunner) LocalAgentID(string) string { return "" }

// Open 签发页面 token 并请求 twin-runner 打开用户页面。
func (r *ServerRunner) Open(ctx context.Context, userID, mode string) error {
	token, err := r.tokens.Token(ctx, userID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTokenUnavailable, err)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrTokenUnavailable
	}
	return r.client.Open(ctx, OpenRequest{UserID: userID, Token: token, Mode: mode})
}

// Close 请求 twin-runner 关闭用户页面。
func (r *ServerRunner) Close(ctx context.Context, userID, reason string) error {
	return r.client.Close(ctx, userID, reason)
}

// Sessions 查询 twin-runner 上该用户的页面。
func (r *ServerRunner) Sessions(ctx context.Context, userID string) ([]SessionInfo, error) {
	all, err := r.client.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SessionInfo, 0, 1)
	for _, session := range all {
		if session.UserID == userID {
			out = append(out, session)
		}
	}
	return out, nil
}

// SetActive 上报任务活动，避免 twin-runner 在任务执行中按空闲回收页面。
func (r *ServerRunner) SetActive(ctx context.Context, userID string, active bool) error {
	return r.client.SetActive(ctx, userID, active)
}
