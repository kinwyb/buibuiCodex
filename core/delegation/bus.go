// Package delegation 提供与具体渠道、执行器实现无关的数字分身委派总线。
package delegation

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// ErrExecutorUnavailable 表示请求的执行器类型没有注册在线实现。
var ErrExecutorUnavailable = errors.New("delegation executor unavailable")

// Executor 接收委派任务并处理任务取消。
type Executor interface {
	Delegate(ctx context.Context, req messages.DelegationRequest) (*messages.DelegationResult, error)
	CancelLatest(ctx context.Context, origin messages.DelegationOrigin) (bool, error)
}

// Bus 按执行器类型路由数字分身任务。
type Bus struct {
	mu        sync.RWMutex
	executors map[messages.ExecutorType]Executor
}

// NewBus 创建通用数字分身总线。
func NewBus() *Bus {
	return &Bus{executors: make(map[messages.ExecutorType]Executor)}
}

// Register 注册一种执行器实现。
func (b *Bus) Register(kind messages.ExecutorType, executor Executor) error {
	if b == nil {
		return errors.New("delegation bus is nil")
	}
	if kind == "" {
		return errors.New("delegation executor type is required")
	}
	if executor == nil {
		return errors.New("delegation executor is required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.executors[kind]; exists {
		return fmt.Errorf("delegation executor %q already registered", kind)
	}
	b.executors[kind] = executor
	return nil
}

// Delegate 把任务路由给请求指定的执行器类型，未指定时使用 Web 执行器。
func (b *Bus) Delegate(ctx context.Context, req messages.DelegationRequest) (*messages.DelegationResult, error) {
	executor, err := b.executor(req.Executor)
	if err != nil {
		return nil, err
	}
	if req.Executor == "" {
		req.Executor = messages.ExecutorWeb
	}
	return executor.Delegate(ctx, req)
}

// CancelLatest 取消指定执行器类型中与来源相关的最近任务。
func (b *Bus) CancelLatest(ctx context.Context, kind messages.ExecutorType, origin messages.DelegationOrigin) (bool, error) {
	executor, err := b.executor(kind)
	if err != nil {
		return false, err
	}
	return executor.CancelLatest(ctx, origin)
}

func (b *Bus) executor(kind messages.ExecutorType) (Executor, error) {
	if b == nil {
		return nil, ErrExecutorUnavailable
	}
	if kind == "" {
		kind = messages.ExecutorWeb
	}
	b.mu.RLock()
	executor := b.executors[kind]
	b.mu.RUnlock()
	if executor == nil {
		return nil, fmt.Errorf("%w: %s", ErrExecutorUnavailable, kind)
	}
	return executor, nil
}
