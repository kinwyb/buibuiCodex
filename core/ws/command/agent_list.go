// 本文件实现 agent.list 命令：返回当前用户可见的 agent 与默认 agent。

package command

import (
	"context"

	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
)

// AgentInfos 汇总指定用户可见的 agent 列表。
func AgentInfos(src AgentSource, userID string) []protocol.AgentInfo {
	if src == nil {
		return nil
	}
	agents := src.ListAgentsFor(userID)
	infos := make([]protocol.AgentInfo, 0, len(agents))
	for _, info := range agents {
		infos = append(infos, protocol.AgentInfo{
			Name:        info.ID,
			Description: info.Description,
			Kind:        info.Kind,
			Online:      true,
		})
	}
	return infos
}

// agentList 返回可用 agent 列表
func (r *Registry) agentList(_ context.Context, c *conn.Client, env *protocol.Envelope) {
	defaultAgent := r.deps.DefaultAgent
	if r.deps.Agents != nil {
		if id := r.deps.Agents.DefaultAgentFor(c.UserID()); id != "" {
			defaultAgent = id
		}
	}
	c.SendEnvelope(protocol.NewEnvelope(protocol.KindSystem, protocol.TypeAgentList).
		WithReplyTo(env.ID).
		WithData(&protocol.AgentListData{
			Agents:       AgentInfos(r.deps.Agents, c.UserID()),
			DefaultAgent: defaultAgent,
		}))
}
