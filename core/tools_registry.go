package core

import (
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
)

// 旧版 core 流程的全局工具组注册表。
//
// 新流程已改为 internal/agents/tools.Registry 实例；这里只保留旧流程装配期使用的
// 全局表，随旧 core.Manager 一起在后续替换中删除。
var toolGroups = map[string]*tools.ToolGroup{}

// RegisterToolGroup 注册工具组。
func RegisterToolGroup(namespace string, desc string, ts ...tools.Tool) {
	toolGroups[namespace] = &tools.ToolGroup{
		Namespace: namespace,
		Desc:      desc,
		Tools:     ts,
	}
}

// GetToolGroups 返回全部工具组。
func GetToolGroups() map[string]*tools.ToolGroup {
	return toolGroups
}

// GetToolGroupByName 根据分组名称获取工具分组。
func GetToolGroupByName(namespace string) *tools.ToolGroup {
	return toolGroups[namespace]
}
