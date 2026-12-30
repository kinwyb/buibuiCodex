package twinrunner

import (
	"context"

	"github.com/kinwyb/buibuiCodex/mcp/edp"
)

// TokenProvider 按用户获取服务端 runner 页面登录 token。
type TokenProvider interface {
	Token(ctx context.Context, userID string) (string, error)
}

// TokenProviderFunc 让普通函数实现 TokenProvider。
type TokenProviderFunc func(ctx context.Context, userID string) (string, error)

// Token 调用底层函数获取 token。
func (f TokenProviderFunc) Token(ctx context.Context, userID string) (string, error) {
	return f(ctx, userID)
}

// EDPTokenProvider 返回默认的 EDP token 提供方。
// 按委派用户直接登录，不走 mcp_server.user_map：页面 WS 身份取自 token 的 EDP 工号，
// 映射成别的账号会导致服务端把执行器挂到另一个 userID 名下，WaitExecutor 永远等不到。
func EDPTokenProvider() TokenProvider {
	return edpTokenProvider(func(userID string) (string, error) {
		return edp.GetToken(userID, false)
	})
}

func edpTokenProvider(getToken func(userID string) (string, error)) TokenProvider {
	return TokenProviderFunc(func(_ context.Context, userID string) (string, error) {
		return getToken(userID)
	})
}
