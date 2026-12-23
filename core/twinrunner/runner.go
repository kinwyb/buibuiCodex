package twinrunner

import (
	"context"
	"time"
)

// SessionInfo 本机 runner 页面的摘要，用于恢复时判断是否已有可复用页面。
type SessionInfo struct {
	UserID       string
	ViewerID     string
	State        string
	Busy         bool
	OpenedAt     time.Time
	LastActiveAt time.Time
}

// LocalRunner 是服务端对“本机 runner”的控制面。
//
// 通过该用户的本机 agent 连接（/ws/agent）下发 executor.open / executor.close /
// executor.sessions 帧；不再有 HTTP 控制面，也不再由服务端签发页面 token——
// 本机 app 用自己登录得到的 token 注入页面。
type LocalRunner interface {
	// Available 本机连接是否在线、已启用数字分身且存在数字分身 profile。
	Available(userID string) bool
	// TwinAgentID 数字分身使用的本机 agent（local:<userID>:<profile>）；不可用时返回空。
	TwinAgentID(userID string) string
	// Open 让本机 runner 按 mode 启动页面执行器。
	Open(ctx context.Context, userID, mode string) error
	// Close 让本机关闭页面执行器。
	Close(ctx context.Context, userID, reason string) error
	// Sessions 查询本机当前打开的页面执行器。
	Sessions(ctx context.Context, userID string) ([]SessionInfo, error)
}
