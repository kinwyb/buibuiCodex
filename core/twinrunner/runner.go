package twinrunner

import (
	"context"
	"time"
)

// SessionInfo runner 页面的摘要，用于恢复时判断是否已有可复用页面。
type SessionInfo struct {
	UserID       string    `json:"userID"`
	ViewerID     string    `json:"viewerID"`
	State        string    `json:"state"`
	Busy         bool      `json:"busy"`
	OpenedAt     time.Time `json:"openedAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
}

// LocalRunner 是服务端对页面 runner 的控制面。
//
// 本机 runner 走 /ws/agent 连接下发 executor.open / executor.close / executor.sessions 帧，
// 页面 token 由本机 app 自己登录得到；服务端 twin-runner 走 HTTP 控制面，token 由服务端签发。
// 两者由 ChainRunner 按「本机优先、服务端兜底」组合使用。
type LocalRunner interface {
	// Available 是否有可用的 runner：本机连接在线且启用数字分身，或已配置服务端 twin-runner。
	Available(userID string) bool
	// LocalAgentID 本机优先执行的 agent（local:<userID>:<profile>）；本机不在线时返回空。
	LocalAgentID(userID string) string
	// Open 让 runner 按 mode 启动页面执行器。
	Open(ctx context.Context, userID, mode string) error
	// Close 让 runner 关闭页面执行器。
	Close(ctx context.Context, userID, reason string) error
	// Sessions 查询 runner 当前打开的页面执行器。
	Sessions(ctx context.Context, userID string) ([]SessionInfo, error)
}
