package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/views"
)

const adminClientFile = "admin-client.json"

type clientConfig struct {
	BaseURL      string `json:"base_url"`
	AdminAuthKey string `json:"admin_auth_key"`
}

type app struct {
	store      *state.Store
	load       func(context.Context) (api.Overview, error)
	newClient  func(context.Context) (*api.Client, error)
	agentSplit float32
	agentList  ui.ListState
	win        *mygo.Window
}

func newApp() *app {
	a := &app{
		store:      state.New(),
		agentSplit: 520,
	}
	a.load = a.loadFromUserData
	a.newClient = a.clientFromUserData
	return a
}

func (a *app) view(c *ui.Context) {
	views.Shell(c, a.store.Snapshot(), views.Actions{
		SetPage:          a.setPage,
		Reload:           a.reload,
		ReloadAgents:     a.reloadAgents,
		SelectAgent:      a.store.SelectAgent,
		DiscardAgent:     a.store.DiscardAgentDraft,
		NewAgent:         a.store.NewAgent,
		UpdateAgentDraft: a.store.UpdateAgentDraft,
		SaveAgent:        a.saveAgent,
		ActivateAgent:    a.activateAgent,
		AgentSplit:       &a.agentSplit,
		AgentList:        &a.agentList,
	})
}

func (a *app) reload() {
	if a.load == nil || !a.store.BeginLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		overview, err := a.load(ctx)
		a.store.Finish(overview, err)
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) setPage(page state.Page) {
	a.store.SetPage(page)
	if page == state.PageAgents && !a.store.AgentsLoaded() {
		a.reloadAgents()
	}
}

func (a *app) reloadAgents() {
	if !a.store.BeginAgentsLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishAgents(api.AgentsSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadAgents(ctx)
			a.store.FinishAgents(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveAgent(draft state.AgentDraft) {
	if !a.store.BeginAgentAction() {
		return
	}
	page := a.store.Snapshot().Agents
	value := agentsValue(page, draft)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveAgents(ctx, value, page.ActiveRevision, draft.Note)
			if err == nil {
				a.store.FinishAgentSave(result, value)
			}
		}
		if err != nil {
			a.store.FailAgentAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateAgent() {
	page := a.store.Snapshot().Agents
	if page.CandidateRevision == 0 || page.ActiveRevision == 0 || !a.store.BeginAgentAction() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ActivationResult
			result, err = client.ActivateRevision(
				ctx,
				page.CandidateRevision,
				page.ActiveRevision,
				"从 MyGo Agent Inspector 激活",
			)
			if err == nil {
				a.store.FinishAgentActivate(result)
			}
		}
		if err != nil {
			a.store.FailAgentAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func agentsValue(page state.AgentPage, draft state.AgentDraft) api.AgentsValue {
	value := api.AgentsValue{
		Agent:  page.DefaultAgent,
		Agents: append([]api.Agent(nil), page.Agents...),
	}
	edited := api.Agent{
		Name:         draft.Name,
		Description:  draft.Description,
		Provider:     draft.Provider,
		Model:        draft.Model,
		DockerImage:  draft.DockerImage,
		EnableMemory: draft.EnableMemory,
	}
	if !draft.UseAllMCP {
		edited.MCP = append([]string(nil), draft.MCP...)
	}
	if draft.New {
		value.Agents = append(value.Agents, edited)
	} else {
		for i := range value.Agents {
			if value.Agents[i].Name == draft.OriginalName {
				edited.MCPProvider = value.Agents[i].MCPProvider
				value.Agents[i] = edited
				break
			}
		}
	}
	switch {
	case draft.IsDefault:
		value.Agent = draft.Name
	case page.DefaultAgent == draft.OriginalName:
		value.Agent = ""
	}
	return value
}

func (a *app) loadFromUserData(ctx context.Context) (api.Overview, error) {
	client, err := a.newClient(ctx)
	if err != nil {
		return api.Overview{}, err
	}
	return client.LoadOverview(ctx)
}

func (a *app) clientFromUserData(ctx context.Context) (*api.Client, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return nil, fmt.Errorf("定位 MyGo 用户数据目录: %w", err)
	}
	return readClient(filepath.Join(dir, adminClientFile))
}

func readClient(path string) (*api.Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", path, err)
	}
	var cfg clientConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.AdminAuthKey))
	if err != nil {
		return nil, fmt.Errorf("%s 的 admin_auth_key 不是有效 base64: %w", path, err)
	}
	client, err := api.New(cfg.BaseURL, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return client, nil
}

func main() {
	a := newApp()
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     "Buibui Config Admin",
			Width:     1120,
			Height:    760,
			MinWidth:  760,
			MinHeight: 520,
			StateKey:  "app",
			Content:   ui.View(a.view),
		})
		a.reload()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
