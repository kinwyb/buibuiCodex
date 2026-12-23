package command

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// scopedAgentSource 模拟按用户过滤的 agent 来源（服务端共享 agent + 本机 agent）。
type scopedAgentSource struct {
	agents   map[string][]common.AgentInfo
	defaults map[string]string
}

func (s scopedAgentSource) ListAgentsFor(userID string) []common.AgentInfo {
	return s.agents[userID]
}

func (s scopedAgentSource) DefaultAgentFor(userID string) string {
	return s.defaults[userID]
}

func (s scopedAgentSource) AgentSkills(context.Context, string) ([]messages.Skill, error) {
	return nil, nil
}

func newScopedAgentSource() scopedAgentSource {
	shared := common.AgentInfo{ID: "codex", Description: "服务端 Codex", Kind: "codex"}
	localU1 := common.AgentInfo{ID: "local:u1:codex", Description: "本机 Codex", Kind: "local", Owner: "u1"}
	return scopedAgentSource{
		agents: map[string][]common.AgentInfo{
			"u1": {shared, localU1},
			"u2": {shared},
		},
		defaults: map[string]string{
			"u1": "local:u1:codex",
			"u2": "codex",
		},
	}
}

func TestAgentListIsUserScoped(t *testing.T) {
	reg, hub := newTestRegistry(nil, newScopedAgentSource())

	c1 := newTestClientAs(hub, "u1")
	env := protocol.NewEnvelope(protocol.KindClient, protocol.TypeAgentList)
	reg.Dispatch(context.Background(), c1, env)
	raw := <-c1.Outbound()
	resp, body := protocol.DecodeEnvelope(raw)
	if body != nil {
		t.Fatalf("解析 agent.list 失败: %+v", body)
	}
	var data protocol.AgentListData
	if err := resp.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	if len(data.Agents) != 2 ||
		data.Agents[0].Name != "codex" ||
		data.Agents[1].Name != "local:u1:codex" ||
		data.Agents[1].Kind != "local" ||
		!data.Agents[1].Online {
		t.Fatalf("u1 agents = %+v", data.Agents)
	}
	if data.DefaultAgent != "local:u1:codex" {
		t.Fatalf("u1 default agent = %q", data.DefaultAgent)
	}

	c2 := newTestClientAs(hub, "u2")
	env = protocol.NewEnvelope(protocol.KindClient, protocol.TypeAgentList)
	reg.Dispatch(context.Background(), c2, env)
	raw = <-c2.Outbound()
	resp, _ = protocol.DecodeEnvelope(raw)
	data = protocol.AgentListData{}
	if err := resp.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	if len(data.Agents) != 1 || data.Agents[0].Name != "codex" || data.DefaultAgent != "codex" {
		t.Fatalf("u2 agent list = %+v", data)
	}
}

func TestChatSendRejectsOtherUsersLocalAgent(t *testing.T) {
	reg, hub := newTestRegistry(nil, newScopedAgentSource())
	c := newTestClientAs(hub, "u2")

	env := protocol.NewEnvelope(protocol.KindClient, protocol.TypeChatSend).
		WithData(&protocol.ChatSendData{ChatID: "c1", Content: "hi", Agent: "local:u1:codex"})
	reg.Dispatch(context.Background(), c, env)

	raw := <-c.Outbound()
	resp, _ := protocol.DecodeEnvelope(raw)
	var errBody protocol.ErrorBody
	if err := resp.DecodeData(&errBody); err != nil {
		t.Fatal(err)
	}
	if resp.Type != protocol.TypeError || errBody.Code != protocol.CodeAgentNotFound {
		t.Fatalf("越权选择本机 agent 应被拒绝，实际 %s %+v", resp.Type, errBody)
	}
}
