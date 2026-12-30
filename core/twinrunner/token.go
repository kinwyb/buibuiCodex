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
func EDPTokenProvider() TokenProvider {
	return edpTokenProvider(edp.GetToken)
}

func edpTokenProvider(getToken func(userID string) (string, error)) TokenProvider {
	return TokenProviderFunc(func(_ context.Context, userID string) (string, error) {
		return getToken(userID)
	})
}
