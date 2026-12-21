// Package tools 提供 agent 可调用的本地动态工具：工具定义、命名空间注册表与内置工具。
package tools

import (
	"context"
	"fmt"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/common"
)

// ToolInput 工具参数 JSON Schema。
type ToolInput struct {
	Type       string                    `json:"type"`
	Properties map[string]ToolProperties `json:"properties"`
	Required   []string                  `json:"required,omitempty"`
}

// ToolProperties 单个参数描述。
type ToolProperties struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

// Tool 工具接口
type Tool interface {
	// Name 工具名称
	Name() string
	// Description 工具描述
	Description() string
	// Parameters JSON Schema 参数定义
	Parameters() ToolInput
	// Execute 执行工具，返回结果文本
	Execute(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error)
}

// BaseTool 基础工具，用函数实现工具
type BaseTool struct {
	name        string
	description string
	parameters  ToolInput
	execute     func(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error)
}

// NewBaseTool 创建不依赖会话上下文的工具
func NewBaseTool(name, description string, parameters ToolInput, fn func(ctx context.Context, params map[string]any) (string, error)) *BaseTool {
	var execute func(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error)
	if fn != nil {
		execute = func(ctx context.Context, _ *common.AgentMessage, params map[string]any) (string, error) {
			return fn(ctx, params)
		}
	}
	return &BaseTool{name: name, description: description, parameters: parameters, execute: execute}
}

// NewBaseToolWithState 创建依赖会话上下文（如发送目标、委派来源）的工具
func NewBaseToolWithState(name, description string, parameters ToolInput, fn func(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error)) *BaseTool {
	return &BaseTool{name: name, description: description, parameters: parameters, execute: fn}
}

func (t *BaseTool) Name() string { return t.name }

func (t *BaseTool) Description() string { return t.description }

func (t *BaseTool) Parameters() ToolInput { return t.parameters }

func (t *BaseTool) Execute(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error) {
	if t.execute == nil {
		return "", fmt.Errorf("工具 %s 未实现执行函数", t.name)
	}
	return t.execute(ctx, state, params)
}

// ToolGroup 命名空间下的一组工具
type ToolGroup struct {
	Namespace string
	Desc      string
	Tools     []Tool
}

// Registry 工具注册表（并发安全），按命名空间分组并保持注册顺序。
type Registry struct {
	mu     sync.RWMutex
	groups map[string]*ToolGroup
	order  []string
}

// NewRegistry 创建工具注册表
func NewRegistry() *Registry {
	return &Registry{groups: make(map[string]*ToolGroup)}
}

// Register 在指定命名空间下注册工具；同一命名空间可多次注册，工具会追加。
func (r *Registry) Register(namespace, desc string, ts ...Tool) {
	if r == nil || namespace == "" || len(ts) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	group, ok := r.groups[namespace]
	if !ok {
		group = &ToolGroup{Namespace: namespace}
		r.groups[namespace] = group
		r.order = append(r.order, namespace)
	}
	if desc != "" {
		group.Desc = desc
	}
	group.Tools = append(group.Tools, ts...)
}

// RegisterGroup 注册整个工具组
func (r *Registry) RegisterGroup(group *ToolGroup) {
	if r == nil || group == nil || group.Namespace == "" {
		return
	}
	r.Register(group.Namespace, group.Desc, group.Tools...)
}

// Groups 返回按注册顺序排列的工具组快照
func (r *Registry) Groups() []*ToolGroup {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ToolGroup, 0, len(r.order))
	for _, ns := range r.order {
		if group := r.groups[ns]; group != nil && len(group.Tools) > 0 {
			out = append(out, group)
		}
	}
	return out
}

// Group 返回指定命名空间的工具组
func (r *Registry) Group(namespace string) (*ToolGroup, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	group, ok := r.groups[namespace]
	return group, ok
}

// Empty 是否未注册任何工具
func (r *Registry) Empty() bool {
	if r == nil {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, group := range r.groups {
		if len(group.Tools) > 0 {
			return false
		}
	}
	return true
}
