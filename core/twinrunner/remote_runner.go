package twinrunner

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
)

// RemoteRunner 把 internal/agents/remote.Hub 适配成 LocalRunner。
//
// 只做类型转换与错误归一，不保存任何状态：连接在线与否、页面是否打开都由本机侧维护。
type RemoteRunner struct {
	hub *remote.Hub
}

// NewRemoteRunner 创建本机 runner 适配器。
func NewRemoteRunner(hub *remote.Hub) *RemoteRunner {
	return &RemoteRunner{hub: hub}
}

// Available 判断本机是否具备数字分身服务能力。
func (r *RemoteRunner) Available(userID string) bool {
	return r != nil && r.hub != nil && r.hub.RunnerAvailable(userID)
}

// LocalAgentID 返回本机优先执行的 agent。
func (r *RemoteRunner) LocalAgentID(userID string) string {
	if r == nil || r.hub == nil {
		return ""
	}
	return r.hub.LocalAgentID(userID)
}

// Open 通知本机 runner 启动页面执行器（页面就绪由 ws.Server.WaitExecutor 等待）。
func (r *RemoteRunner) Open(ctx context.Context, userID, mode string) error {
	if r == nil || r.hub == nil {
		return ErrTwinOffline
	}
	if err := r.hub.OpenExecutor(ctx, userID, mode); err != nil {
		if errors.Is(err, remote.ErrNotConnected) {
			return fmt.Errorf("%w: %v", ErrTwinOffline, err)
		}
		return fmt.Errorf("%w: %w", ErrRunnerOpenFailed, err)
	}
	return nil
}

// Close 通知本机关闭页面执行器；连接已断开时视为已关闭（幂等）。
func (r *RemoteRunner) Close(ctx context.Context, userID, reason string) error {
	if r == nil || r.hub == nil {
		return nil
	}
	if err := r.hub.CloseExecutor(ctx, userID, reason); err != nil {
		if errors.Is(err, remote.ErrNotConnected) {
			return nil
		}
		return fmt.Errorf("%w: %w", ErrRunnerUnavailable, err)
	}
	return nil
}

// Sessions 查询本机当前打开的页面执行器。
func (r *RemoteRunner) Sessions(ctx context.Context, userID string) ([]SessionInfo, error) {
	if r == nil || r.hub == nil {
		return nil, ErrTwinOffline
	}
	sessions, err := r.hub.ExecutorSessions(ctx, userID)
	if err != nil {
		if errors.Is(err, remote.ErrNotConnected) {
			return nil, fmt.Errorf("%w: %v", ErrTwinOffline, err)
		}
		return nil, fmt.Errorf("%w: %w", ErrRunnerUnavailable, err)
	}
	out := make([]SessionInfo, 0, len(sessions))
	for _, item := range sessions {
		out = append(out, SessionInfo{
			UserID:       userID,
			ViewerID:     item.ViewerID,
			State:        item.State,
			Busy:         item.Busy,
			OpenedAt:     time.UnixMilli(item.OpenedAt),
			LastActiveAt: time.UnixMilli(item.LastActiveAt),
		})
	}
	return out, nil
}
