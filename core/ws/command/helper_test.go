// 本文件存放各命令测试共用的桩与构造器。

package command

import (
	"context"

	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

type fakeAgents []string

func (f fakeAgents) ListAgentsFor(string) []common.AgentInfo {
	out := make([]common.AgentInfo, 0, len(f))
	for _, id := range f {
		out = append(out, common.AgentInfo{ID: id, Kind: "codex"})
	}
	return out
}

func (f fakeAgents) DefaultAgentFor(string) string {
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

func (f fakeAgents) AgentSkills(context.Context, string) ([]messages.Skill, error) {
	return nil, nil
}

func newTestRegistry(msgBus *common.MessageBus, agents AgentSource) (*Registry, *conn.Hub) {
	return newTestRegistryWithTurns(msgBus, agents, nil)
}

func newTestRegistryWithTurns(msgBus *common.MessageBus, agents AgentSource, turns TurnReader) (*Registry, *conn.Hub) {
	hub := conn.NewHub()
	return NewRegistry(Deps{
		Bus:          msgBus,
		Hub:          hub,
		Agents:       agents,
		Turns:        turns,
		Channel:      "ws",
		DefaultAgent: "codex",
	}), hub
}

func newTestClient(hub *conn.Hub) *conn.Client {
	return newTestClientAs(hub, "web")
}

func newTestClientAs(hub *conn.Hub, userID string) *conn.Client {
	c := conn.NewClient(conn.Config{SendBuffer: 8}, nil, hub, nil, conn.Identity{UserID: userID})
	hub.Add(c)
	return c
}

type fakeTurnReader struct {
	threads           []db.SessionThread
	turns             map[string][]db.SessionTurn
	queries           []db.TurnQuery
	turnEvents        map[string][]db.TurnEvent
	eventQueries      []db.TurnEventQuery
	pageThreads       []db.SessionThread
	pageQueries       []db.ThreadQuery
	summaries         map[string]db.ThreadSummary
	threadDeleteCalls []threadDeleteCall
}

type threadDeleteCall struct {
	SessionID string
	ThreadID  string
}

func (f *fakeTurnReader) ThreadPage(_ context.Context, q db.ThreadQuery) ([]db.SessionThread, error) {
	f.pageQueries = append(f.pageQueries, q)
	return filterActiveThreads(f.pageThreads), nil
}

func (f *fakeTurnReader) ThreadSummaries(_ context.Context, _ []string) (map[string]db.ThreadSummary, error) {
	return f.summaries, nil
}

func (f *fakeTurnReader) ThreadList(_ context.Context, _ string) ([]db.SessionThread, error) {
	return filterActiveThreads(f.threads), nil
}

func (f *fakeTurnReader) ThreadQueryByID(_ context.Context, threadID string) *db.SessionThread {
	for i := range f.threads {
		if f.threads[i].ThreadID == threadID && !f.threads[i].IsDel {
			return &f.threads[i]
		}
	}
	return nil
}

func (f *fakeTurnReader) ThreadDelete(_ context.Context, sessionID string, threadID string) error {
	f.threadDeleteCalls = append(f.threadDeleteCalls, threadDeleteCall{SessionID: sessionID, ThreadID: threadID})
	for i := range f.threads {
		if f.threads[i].SessionID == sessionID && f.threads[i].ThreadID == threadID {
			f.threads[i].IsDel = true
		}
	}
	return nil
}

func (f *fakeTurnReader) TurnList(_ context.Context, q db.TurnQuery) ([]db.SessionTurn, error) {
	f.queries = append(f.queries, q)
	if q.ThreadID != "" && f.isThreadDeleted(q.ThreadID) {
		return nil, nil
	}
	return f.turns[q.ThreadID], nil
}

func (f *fakeTurnReader) TurnQueryByID(_ context.Context, turnID string) *db.SessionTurn {
	for _, list := range f.turns {
		for i := range list {
			if list[i].TurnID == turnID {
				return &list[i]
			}
		}
	}
	return nil
}

func (f *fakeTurnReader) TurnEventList(_ context.Context, q db.TurnEventQuery) ([]db.TurnEvent, error) {
	f.eventQueries = append(f.eventQueries, q)
	var out []db.TurnEvent
	for _, id := range q.TurnIDs {
		out = append(out, f.turnEvents[id]...)
	}
	return out, nil
}

func filterActiveThreads(list []db.SessionThread) []db.SessionThread {
	out := make([]db.SessionThread, 0, len(list))
	for _, thread := range list {
		if !thread.IsDel {
			out = append(out, thread)
		}
	}
	return out
}

func (f *fakeTurnReader) isThreadDeleted(threadID string) bool {
	for _, thread := range f.threads {
		if thread.ThreadID == threadID {
			return thread.IsDel
		}
	}
	return false
}
