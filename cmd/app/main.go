package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/views"
)

const (
	adminClientFile     = "admin-client.json"
	defaultAdminBaseURL = "http://127.0.0.1:9091"
)

type app struct {
	store         *state.Store
	load          func(context.Context) (api.Overview, error)
	newClient     func(context.Context) (*api.Client, error)
	agentSplit    float32
	agentList     ui.ListState
	providerSplit float32
	providerList  ui.ListState
	mcpSplit      float32
	mcpList       ui.ListState
	mappingSplit  float32
	mappingList   ui.ListState
	channelSplit  float32
	wxComList     ui.ListState
	bindingList   ui.ListState
	taskSplit     float32
	taskList      ui.ListState
	historyList   ui.ListState
	win           *mygo.Window

	profileMu          sync.RWMutex
	activeProfile      string
	clientPath         func() (string, error)
	settingsOpen       bool
	settingsProfile    string
	settingsProfiles   []string
	settingsNewProfile string
	settingsBaseURL    string
	settingsKeyFile    string
	settingsAuthKey    string
	settingsHasKey     bool
	settingsErr        string
	settingsPath       string
}

func newApp() *app {
	a := &app{
		store:         state.New(),
		agentSplit:    520,
		providerSplit: 520,
		mcpSplit:      520,
		mappingSplit:  520,
		channelSplit:  500,
		taskSplit:     460,
		clientPath:    userDataClientPath,
		activeProfile: "默认",
	}
	a.load = a.loadFromUserData
	a.newClient = a.clientFromUserData
	return a
}

func (a *app) view(c *ui.Context) {
	views.Shell(c, a.store.Snapshot(), views.Actions{
		SetPage:     a.setPage,
		Reload:      a.reload,
		Environment: a.currentProfile(),
		Connection: views.ConnectionSettings{
			Open:       &a.settingsOpen,
			Profile:    &a.settingsProfile,
			Profiles:   a.settingsProfiles,
			NewProfile: &a.settingsNewProfile,
			BaseURL:    &a.settingsBaseURL,
			KeyFile:    &a.settingsKeyFile,
			AuthKey:    &a.settingsAuthKey,
			HasKey:     &a.settingsHasKey,
			Error:      &a.settingsErr,
			Path:       &a.settingsPath,
		},
		OpenSettings:            a.openConnectionSettings,
		CloseSettings:           a.closeConnectionSettings,
		SelectSettingsProfile:   a.selectConnectionProfile,
		AddSettingsProfile:      a.addConnectionProfile,
		DeleteSettingsProfile:   a.deleteConnectionProfile,
		SaveSettings:            a.saveConnectionSettings,
		ReloadAgents:            a.reloadAgents,
		SelectAgent:             a.store.SelectAgent,
		DiscardAgent:            a.store.DiscardAgentDraft,
		NewAgent:                a.store.NewAgent,
		UpdateAgentDraft:        a.store.UpdateAgentDraft,
		SaveAgent:               a.saveAgent,
		ActivateAgent:           a.activateAgent,
		AgentSplit:              &a.agentSplit,
		AgentList:               &a.agentList,
		ReloadProviders:         a.reloadProviders,
		SelectProvider:          a.store.SelectProvider,
		DiscardProvider:         a.store.DiscardProviderDraft,
		NewProvider:             a.store.NewProvider,
		UpdateProviderDraft:     a.store.UpdateProviderDraft,
		SaveProvider:            a.saveProvider,
		ActivateProvider:        a.activateProvider,
		ProviderSplit:           &a.providerSplit,
		ProviderList:            &a.providerList,
		ReloadMCP:               a.reloadMCP,
		SelectMCP:               a.store.SelectMCP,
		DiscardMCP:              a.store.DiscardMCPDraft,
		NewMCP:                  a.store.NewMCP,
		UpdateMCPDraft:          a.store.UpdateMCPDraft,
		SaveMCP:                 a.saveMCP,
		DeleteMCP:               a.deleteMCP,
		ActivateMCP:             a.activateMCP,
		MCPSplit:                &a.mcpSplit,
		MCPList:                 &a.mcpList,
		ReloadMappings:          a.reloadMappings,
		SelectMapping:           a.store.SelectMapping,
		DiscardMapping:          a.store.DiscardMappingDraft,
		NewMapping:              a.store.NewMapping,
		UpdateMappingDraft:      a.store.UpdateMappingDraft,
		SaveMapping:             a.saveMapping,
		DeleteMapping:           a.deleteMapping,
		ActivateMapping:         a.activateMapping,
		MappingSplit:            &a.mappingSplit,
		MappingList:             &a.mappingList,
		ReloadChannels:          a.reloadChannels,
		SetChannelTab:           a.store.SetChannelTab,
		SelectWxComAccount:      a.store.SelectWxComAccount,
		NewWxComAccount:         a.store.NewWxComAccount,
		DeleteWxComAccount:      a.store.DeleteWxComAccount,
		SelectBinding:           a.store.SelectBinding,
		NewBinding:              a.store.NewBinding,
		DeleteBinding:           a.store.DeleteBinding,
		UpdateChannelsDraft:     a.store.UpdateChannelsDraft,
		DiscardChannels:         a.store.DiscardChannelsDraft,
		SaveChannels:            a.saveChannels,
		ActivateChannels:        a.activateChannels,
		ChannelSplit:            &a.channelSplit,
		WxComList:               &a.wxComList,
		BindingList:             &a.bindingList,
		ReloadTasks:             a.reloadTasks,
		SelectTask:              a.store.SelectTask,
		DiscardTask:             a.store.DiscardTaskDraft,
		NewTask:                 a.store.NewTask,
		UpdateTaskDraft:         a.store.UpdateTaskDraft,
		UpdateTaskSessionFilter: a.store.UpdateTaskSessionFilter,
		SearchTaskSessions:      a.searchTaskSessions,
		SaveTask:                a.saveTask,
		DeleteTask:              a.deleteTask,
		TaskSplit:               &a.taskSplit,
		TaskList:                &a.taskList,
		ReloadRuntime:           a.reloadRuntime,
		UpdateRuntimeDraft:      a.store.UpdateRuntimeDraft,
		DiscardRuntime:          a.store.DiscardRuntimeDraft,
		SaveRuntime:             a.saveRuntime,
		ActivateRuntime:         a.activateRuntime,
		ReloadHistory:           a.reloadHistory,
		SelectHistory:           a.store.SelectHistoryRevision,
		RequestHistory:          a.store.RequestHistoryActivate,
		CancelHistory:           a.store.CancelHistoryActivate,
		ActivateHistory:         a.activateHistory,
		HistoryList:             &a.historyList,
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
	switch {
	case page == state.PageAgents && !a.store.AgentsLoaded():
		a.reloadAgents()
	case page == state.PageProviders && !a.store.ProvidersLoaded():
		a.reloadProviders()
	case page == state.PageMCP && !a.store.MCPLoaded():
		a.reloadMCP()
	case page == state.PageMappings && !a.store.MappingsLoaded():
		a.reloadMappings()
	case page == state.PageChannels && !a.store.ChannelsLoaded():
		a.reloadChannels()
	case page == state.PageTasks && !a.store.TasksLoaded():
		a.reloadTasks()
	case page == state.PageRuntime && !a.store.RuntimeLoaded():
		a.reloadRuntime()
	case page == state.PageHistory && !a.store.HistoryLoaded():
		a.reloadHistory()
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
			result, err = client.SaveAgents(ctx, value, revisionForSave(page.ActiveRevision, page.WorkingRevision), draft.Note)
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

func (a *app) reloadProviders() {
	if !a.store.BeginProvidersLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishProviders(api.ProvidersSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadProviders(ctx)
			a.store.FinishProviders(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveProvider(draft state.ProviderDraft) {
	page := a.store.Snapshot().Providers
	if draft.New {
		for _, item := range page.Items {
			if item.Name == draft.Name {
				if a.store.BeginProviderAction() {
					a.store.FailProviderAction(&api.APIError{
						Status:  422,
						Code:    "config_invalid",
						Message: "配置校验失败",
						Fields: []api.ErrorField{{
							Path:    "providers." + draft.Name,
							Message: "Provider 名称已存在",
						}},
					})
				}
				return
			}
		}
	}
	if !a.store.BeginProviderAction() {
		return
	}
	value, secrets, clearSecrets, configured := providersValue(page, draft)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveModule(
				ctx,
				"providers",
				value,
				secrets,
				clearSecrets,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				draft.Note,
			)
			if err == nil {
				a.store.FinishProviderSave(result, value, configured)
			}
		}
		if err != nil {
			a.store.FailProviderAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateProvider() {
	page := a.store.Snapshot().Providers
	if page.CandidateRevision == 0 || page.ActiveRevision == 0 || !a.store.BeginProviderAction() {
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
				"从 MyGo Provider Inspector 激活",
			)
			if err == nil {
				a.store.FinishProviderActivate(result)
			}
		}
		if err != nil {
			a.store.FailProviderAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) reloadMCP() {
	if !a.store.BeginMCPLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishMCP(api.MCPSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadMCP(ctx)
			a.store.FinishMCP(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveMCP(draft state.MCPDraft) {
	if !a.store.BeginMCPAction() {
		return
	}
	page := a.store.Snapshot().MCP
	value, secrets, clearSecrets := mcpValue(page, draft)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveModule(
				ctx,
				"mcp",
				value,
				secrets,
				clearSecrets,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				draft.Note,
			)
			if err == nil {
				a.store.FinishMCPSave(result, value, draft)
			}
		}
		if err != nil {
			a.store.FailMCPAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) deleteMCP() {
	page := a.store.Snapshot().MCP
	name := page.Selected
	if name == "" || !a.store.BeginMCPAction() {
		return
	}
	value := api.MCPValue{MCP: make([]api.MCPServer, 0, len(page.Items))}
	for _, item := range page.Items {
		if item.Config.Name != name {
			value.MCP = append(value.MCP, item.Config)
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveModule(
				ctx,
				"mcp",
				value,
				nil,
				nil,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				"删除 MCP "+name,
			)
			if err == nil {
				a.store.FinishMCPDelete(result, value, name)
			}
		}
		if err != nil {
			a.store.FailMCPAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateMCP() {
	page := a.store.Snapshot().MCP
	if page.CandidateRevision == 0 || page.ActiveRevision == 0 || !a.store.BeginMCPAction() {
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
				"从 MyGo MCP Inspector 激活",
			)
			if err == nil {
				a.store.FinishMCPActivate(result)
			}
		}
		if err != nil {
			a.store.FailMCPAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) reloadMappings() {
	if !a.store.BeginMappingsLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishMappings(api.UserMappingsSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadMappings(ctx)
			a.store.FinishMappings(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveMapping(draft state.MappingDraft) {
	if !a.store.BeginMappingAction() {
		return
	}
	page := a.store.Snapshot().Mappings
	value := userMappingsValue(page, draft)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveMappings(
				ctx,
				value,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				draft.Note,
			)
			if err == nil {
				a.store.FinishMappingSave(result, value, draft)
			}
		}
		if err != nil {
			a.store.FailMappingAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) deleteMapping() {
	page := a.store.Snapshot().Mappings
	if page.Selected < 0 || page.Selected >= len(page.Items) || !a.store.BeginMappingAction() {
		return
	}
	value := api.UserMappingsValue{
		Mappings: append(append([]api.UserMapping(nil), page.Items[:page.Selected]...), page.Items[page.Selected+1:]...),
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveMappings(
				ctx,
				value,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				"删除用户映射",
			)
			if err == nil {
				a.store.FinishMappingSave(result, value, state.MappingDraft{OriginalIndex: -1})
			}
		}
		if err != nil {
			a.store.FailMappingAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateMapping() {
	page := a.store.Snapshot().Mappings
	if page.CandidateRevision == 0 || page.ActiveRevision == 0 || !a.store.BeginMappingAction() {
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
				"从 MyGo 用户映射页面激活",
			)
			if err == nil {
				a.store.FinishMappingActivate(result)
			}
		}
		if err != nil {
			a.store.FailMappingAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) reloadChannels() {
	if !a.store.BeginChannelsLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishChannels(api.ChannelsSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadChannels(ctx)
			a.store.FinishChannels(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveChannels() {
	page := a.store.Snapshot().Channels
	if !page.Loaded || !a.store.BeginChannelAction() {
		return
	}
	draft := page.Draft
	if draft.Account.New {
		draft.Account.ID = strings.TrimSpace(draft.Account.ID)
		page.Draft.Account.ID = draft.Account.ID
	}
	if err := validateWxComDraft(page, draft.Account); err != nil {
		a.store.FailChannelAction(err)
		return
	}
	value, secrets, clearSecrets := channelsValue(page)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveModule(
				ctx,
				"channels",
				value,
				secrets,
				clearSecrets,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				draft.Note,
			)
			if err == nil {
				a.store.FinishChannelsSave(
					result,
					value,
					secrets,
					clearSecrets,
					draft.Account.ID,
				)
			}
		}
		if err != nil {
			a.store.FailChannelAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateChannels() {
	page := a.store.Snapshot().Channels
	if !page.Loaded || page.CandidateRevision == 0 || page.ActiveRevision == 0 ||
		!a.store.BeginChannelAction() {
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
				"从 MyGo Channel 页面激活",
			)
			if err == nil {
				a.store.FinishChannelsActivate(result)
			}
		}
		if err != nil {
			a.store.FailChannelAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) reloadTasks() {
	if !a.store.BeginTasksLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishTasks(api.TasksSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadTasks(ctx)
			a.store.FinishTasks(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) searchTaskSessions() {
	filter := a.store.Snapshot().Tasks.SessionFilter
	if !a.store.BeginTaskSessionSearch() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		var results []api.TaskSession
		if err == nil {
			results, err = client.LoadTaskSessions(ctx, filter.Channel, filter.UserID, 100)
		}
		a.store.FinishTaskSessionSearch(results, err)
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveTask(draft state.TaskDraft) {
	if !a.store.BeginTaskAction() {
		return
	}
	task := api.Task{
		ID:          draft.OriginalID,
		Name:        draft.Name,
		Description: draft.Description,
		Enabled:     draft.Enabled,
		OneTime:     draft.OneTime,
		Cron:        draft.Cron,
		SessionID:   draft.SessionID,
		Content:     draft.Content,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var saved api.Task
			saved, err = client.SaveTask(ctx, draft.OriginalID, task)
			if err == nil {
				a.store.FinishTaskSave(saved)
			}
		}
		if err != nil {
			a.store.FailTaskAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) deleteTask() {
	page := a.store.Snapshot().Tasks
	taskID := page.Selected
	if taskID == "" || !a.store.BeginTaskAction() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			err = client.DeleteTask(ctx, taskID)
			if err == nil {
				a.store.FinishTaskDelete(taskID)
			}
		}
		if err != nil {
			a.store.FailTaskAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) reloadRuntime() {
	if !a.store.BeginRuntimeLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishRuntime(api.RuntimeSnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadRuntime(ctx)
			a.store.FinishRuntime(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) saveRuntime() {
	page := a.store.Snapshot().Runtime
	if !page.Loaded || !a.store.BeginRuntimeAction() {
		return
	}
	draft := page.Draft
	value, secrets, clearSecrets := runtimeValue(page)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err == nil {
			var result api.ModuleSaveResult
			result, err = client.SaveModule(
				ctx,
				"runtime",
				value,
				secrets,
				clearSecrets,
				revisionForSave(page.ActiveRevision, page.WorkingRevision),
				draft.Note,
			)
			if err == nil {
				a.store.FinishRuntimeSave(result, value, secrets, clearSecrets)
			}
		}
		if err != nil {
			a.store.FailRuntimeAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateRuntime() {
	page := a.store.Snapshot().Runtime
	if !page.Loaded || page.CandidateRevision == 0 || page.ActiveRevision == 0 ||
		!a.store.BeginRuntimeAction() {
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
				"从 MyGo 运行参数页面激活",
			)
			if err == nil {
				a.store.FinishRuntimeActivate(result)
			}
		}
		if err != nil {
			a.store.FailRuntimeAction(err)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) reloadHistory() {
	if !a.store.BeginHistoryLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := a.newClient(ctx)
		if err != nil {
			a.store.FinishHistory(api.HistorySnapshot{}, err)
		} else {
			snapshot, loadErr := client.LoadRevisions(ctx)
			a.store.FinishHistory(snapshot, loadErr)
		}
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) activateHistory() {
	page := a.store.Snapshot().History
	revision := page.ConfirmRevision
	if revision == 0 || revision == page.ActiveRevision || !a.store.BeginHistoryAction() {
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
				revision,
				page.ActiveRevision,
				"从 MyGo 发布历史回滚",
			)
			if err == nil {
				a.store.FinishHistoryActivate(result)
				if a.store.Snapshot().Overview.RuntimeLoaded {
					a.reload()
				}
			}
		}
		if err != nil {
			a.store.FailHistoryAction(err)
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

func providersValue(
	page state.ProviderPage,
	draft state.ProviderDraft,
) (api.ProvidersValue, map[string]string, []string, bool) {
	value := api.ProvidersValue{
		Provider:  page.DefaultProvider,
		Providers: make(map[string]api.Provider, len(page.Items)+1),
	}
	for _, item := range page.Items {
		value.Providers[item.Name] = item.Value
	}
	if !draft.New {
		delete(value.Providers, draft.OriginalName)
	}
	value.Providers[draft.Name] = api.Provider{
		Provider:     draft.Kind,
		APIBaseURL:   draft.APIBaseURL,
		DefaultModel: draft.DefaultModel,
	}
	switch {
	case draft.IsDefault:
		value.Provider = draft.Name
	case page.DefaultProvider == draft.OriginalName:
		value.Provider = ""
	}

	var secrets map[string]string
	var clearSecrets []string
	configured := draft.APIKeyConfigured
	path := state.SecretPath("providers", draft.Name, "api_key")
	switch {
	case draft.APIKey != "":
		secrets = map[string]string{path: draft.APIKey}
		configured = true
	case draft.ClearAPIKey:
		clearSecrets = []string{path}
		configured = false
	}
	return value, secrets, clearSecrets, configured
}

func mcpValue(page state.MCPPage, draft state.MCPDraft) (api.MCPValue, map[string]string, []string) {
	value := api.MCPValue{MCP: make([]api.MCPServer, 0, len(page.Items)+1)}
	var original *api.MCPServer
	for _, item := range page.Items {
		if !draft.New && item.Config.Name == draft.OriginalName {
			original = &item.Config
			continue
		}
		value.MCP = append(value.MCP, item.Config)
	}
	server := api.MCPServer{
		Name:    draft.Name,
		Enabled: draft.Enabled,
	}
	if draft.Mode == "http" {
		server.URL = draft.URL
		server.Headers = keyValueMap(draft.Headers)
	} else {
		server.Command = draft.Command
		server.Args = splitArgs(draft.Args)
		server.Env = keyValueMap(draft.Env)
	}
	value.MCP = append(value.MCP, server)

	secrets := make(map[string]string)
	if draft.Auth != "" {
		secrets[state.SecretPath("mcp", draft.Name, "auth")] = draft.Auth
	}
	if draft.Mode == "http" {
		for _, entry := range draft.Headers {
			if entry.Key != "" && entry.Value != "" {
				secrets[state.SecretPath("mcp", draft.Name, "http_headers", entry.Key)] = entry.Value
			}
		}
	} else {
		for _, entry := range draft.Env {
			if entry.Key != "" && entry.Value != "" {
				secrets[state.SecretPath("mcp", draft.Name, "env", entry.Key)] = entry.Value
			}
		}
	}
	if len(secrets) == 0 {
		secrets = nil
	}
	var clearSecrets []string
	if draft.ClearAuth && draft.Auth == "" {
		clearSecrets = []string{state.SecretPath("mcp", draft.Name, "auth")}
	}
	if original != nil {
		for key := range original.Env {
			if _, ok := server.Env[key]; !ok {
				clearSecrets = append(clearSecrets, state.SecretPath("mcp", draft.Name, "env", key))
			}
		}
		for key := range original.Headers {
			if _, ok := server.Headers[key]; !ok {
				clearSecrets = append(clearSecrets, state.SecretPath("mcp", draft.Name, "http_headers", key))
			}
		}
	}
	sort.Strings(clearSecrets)
	return value, secrets, clearSecrets
}

func userMappingsValue(page state.MappingPage, draft state.MappingDraft) api.UserMappingsValue {
	items := append([]api.UserMapping(nil), page.Items...)
	mapping := api.UserMapping{
		Type:   draft.Type,
		Scope:  draft.Scope,
		Source: draft.Source,
		Target: draft.Target,
	}
	if draft.New {
		items = append(items, mapping)
	} else if draft.OriginalIndex >= 0 && draft.OriginalIndex < len(items) {
		items[draft.OriginalIndex] = mapping
	}
	return api.UserMappingsValue{Mappings: items}
}

func validateWxComDraft(page state.ChannelPage, draft state.WxComAccountDraft) error {
	if !draft.New {
		return nil
	}
	id := strings.TrimSpace(draft.ID)
	if id == "" {
		return channelValidationError("channels.wxcom.accounts", "账号 ID 不能为空")
	}
	if _, exists := page.Draft.Value.Channels.WxCom.Accounts[id]; exists {
		return channelValidationError("channels.wxcom.accounts."+id, "账号 ID 已存在")
	}
	return nil
}

func channelValidationError(path, message string) error {
	return &api.APIError{
		Status:  422,
		Code:    "config_invalid",
		Message: "配置校验失败",
		Fields:  []api.ErrorField{{Path: path, Message: message}},
	}
}

func channelsValue(page state.ChannelPage) (api.ChannelsValue, map[string]string, []string) {
	value := page.Draft.Value
	if value.Channels.WxCom.Accounts == nil {
		value.Channels.WxCom.Accounts = make(map[string]api.WxComAccount)
	}
	accounts := value.Channels.WxCom.Accounts
	accountDraft := page.Draft.Account
	if accountDraft.New || accountDraft.OriginalID != "" {
		original := accounts[accountDraft.OriginalID]
		mode := accountDraft.Mode
		if mode == "" {
			mode = api.DigitalTwinModeRead
		}
		account := api.WxComAccount{
			Enabled:           accountDraft.Enabled,
			BotID:             accountDraft.BotID,
			WSURL:             original.WSURL,
			HeartbeatInterval: original.HeartbeatInterval,
			ReconnectInterval: original.ReconnectInterval,
			MaxReconnect:      original.MaxReconnect,
			RequestTimeout:    original.RequestTimeout,
			AllowedIDs:        splitArgs(accountDraft.AllowedIDs),
			DefaultAgent:      accountDraft.DefaultAgent,
		}
		if accountDraft.DigitalTwin || len(accountDraft.AllowedSenders) > 0 ||
			len(accountDraft.UserMap) > 0 || accountDraft.FixedUser != "" || original.DigitalTwin != nil {
			privateOnly := accountDraft.PrivateChatOnly
			offlineFallback := accountDraft.OfflineFallback
			if offlineFallback == "" {
				offlineFallback = api.DigitalTwinOfflineFallbackAgent
			}
			account.DigitalTwin = &api.DigitalTwin{
				Enabled:         accountDraft.DigitalTwin,
				Mode:            mode,
				OfflineFallback: offlineFallback,
				PrivateChatOnly: &privateOnly,
				AllowedSenders:  splitArgs(accountDraft.AllowedSenders),
				UserMap:         accountDraft.UserMap,
				FixedUser:       strings.TrimSpace(accountDraft.FixedUser),
			}
		}
		delete(accounts, accountDraft.OriginalID)
		accounts[accountDraft.ID] = account
	}

	secrets := make(map[string]string)
	addSecret := func(path, value string) {
		if value != "" {
			secrets[path] = value
		}
	}
	addSecret("channels.telegram.token", value.Channels.Telegram.Token)
	addSecret("channels.whatsapp.bridge_url", value.Channels.WhatsApp.BridgeURL)
	addSecret("channels.feishu.app_secret", value.Channels.Feishu.AppSecret)
	addSecret("channels.feishu.encrypt_key", value.Channels.Feishu.EncryptKey)
	addSecret("channels.feishu.verification_token", value.Channels.Feishu.VerificationToken)
	if accountDraft.Secret != "" {
		addSecret(state.SecretPath("channels", "wxcom", "accounts", accountDraft.ID, "secret"),
			accountDraft.Secret)
	}

	clearSecrets := make([]string, 0)
	for path, clear := range page.Draft.ClearSecrets {
		if clear {
			clearSecrets = append(clearSecrets, path)
		}
	}
	if accountDraft.ClearSecret && accountDraft.Secret == "" && !accountDraft.New {
		clearSecrets = append(clearSecrets,
			state.SecretPath("channels", "wxcom", "accounts", accountDraft.ID, "secret"))
	}
	sort.Strings(clearSecrets)

	blankChannelSecrets(&value)
	if len(secrets) == 0 {
		secrets = nil
	}
	return value, secrets, clearSecrets
}

func blankChannelSecrets(value *api.ChannelsValue) {
	value.Channels.Telegram.Token = ""
	value.Channels.WhatsApp.BridgeURL = ""
	value.Channels.Feishu.AppSecret = ""
	value.Channels.Feishu.EncryptKey = ""
	value.Channels.Feishu.VerificationToken = ""
	for name, account := range value.Channels.Telegram.Accounts {
		account.Token = ""
		value.Channels.Telegram.Accounts[name] = account
	}
	for name, account := range value.Channels.WhatsApp.Accounts {
		account.Token = ""
		account.BridgeURL = ""
		value.Channels.WhatsApp.Accounts[name] = account
	}
	for name, account := range value.Channels.Feishu.Accounts {
		account.Token = ""
		account.AppSecret = ""
		account.EncryptKey = ""
		account.VerificationToken = ""
		value.Channels.Feishu.Accounts[name] = account
	}
	for name, account := range value.Channels.WxCom.Accounts {
		account.Secret = ""
		value.Channels.WxCom.Accounts[name] = account
	}
}

func runtimeValue(page state.RuntimePage) (api.RuntimeValue, map[string]string, []string) {
	value := page.Draft.Value
	secrets := make(map[string]string)
	if value.WebSocket != nil && value.WebSocket.PageRouter != nil &&
		value.WebSocket.PageRouter.APIKey != "" {
		secrets["websocket.page_router.api_key"] = value.WebSocket.PageRouter.APIKey
	}
	if value.TwinRunner != nil && value.TwinRunner.Secret != "" {
		secrets["twin_runner.secret"] = value.TwinRunner.Secret
	}
	if value.MCPServer != nil && value.MCPServer.ClientSecret != "" {
		secrets["mcp_server.clientSecret"] = value.MCPServer.ClientSecret
	}
	clearSecrets := make([]string, 0)
	for path, clear := range page.Draft.ClearSecrets {
		if clear {
			clearSecrets = append(clearSecrets, path)
		}
	}
	sort.Strings(clearSecrets)
	if value.WebSocket != nil && value.WebSocket.PageRouter != nil {
		value.WebSocket.PageRouter.APIKey = ""
	}
	if value.TwinRunner != nil {
		value.TwinRunner.Secret = ""
	}
	if value.MCPServer != nil {
		value.MCPServer.ClientSecret = ""
	}
	if len(secrets) == 0 {
		secrets = nil
	}
	return value, secrets, clearSecrets
}

func keyValueMap(entries []state.KeyValueDraft) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.Key != "" {
			values[entry.Key] = ""
		}
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

func splitArgs(value string) []string {
	var args []string
	for _, line := range strings.Split(value, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			args = append(args, line)
		}
	}
	return args
}

func revisionForSave(active, working uint64) uint64 {
	if working != 0 {
		return working
	}
	return active
}

func (a *app) loadFromUserData(ctx context.Context) (api.Overview, error) {
	client, err := a.newClient(ctx)
	if err != nil {
		return api.Overview{}, err
	}
	return client.LoadOverview(ctx)
}

func (a *app) clientFromUserData(ctx context.Context) (*api.Client, error) {
	path, err := a.resolveClientPath()
	if err != nil {
		return nil, err
	}
	client, profile, err := readClientProfile(path)
	if err != nil {
		return nil, err
	}
	a.setActiveProfile(profile.Name)
	return client, nil
}

func (a *app) setActiveProfile(name string) {
	if strings.TrimSpace(name) == "" {
		name = "默认"
	}
	a.profileMu.Lock()
	a.activeProfile = name
	a.profileMu.Unlock()
}

func (a *app) currentProfile() string {
	a.profileMu.RLock()
	defer a.profileMu.RUnlock()
	return a.activeProfile
}

func userDataClientPath() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", fmt.Errorf("定位 MyGo 用户数据目录: %w", err)
	}
	return filepath.Join(dir, adminClientFile), nil
}

func (a *app) resolveClientPath() (string, error) {
	if a.clientPath != nil {
		return a.clientPath()
	}
	return userDataClientPath()
}

func (a *app) openConnectionSettings() {
	a.settingsOpen = true
	a.settingsProfile = ""
	a.settingsProfiles = nil
	a.settingsNewProfile = ""
	a.settingsBaseURL = defaultAdminBaseURL
	a.settingsKeyFile = ""
	a.settingsAuthKey = ""
	a.settingsHasKey = false
	a.settingsErr = ""
	a.settingsPath = ""

	path, err := a.resolveClientPath()
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	a.settingsPath = path
	cfg, err := readClientConfigForEdit(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	profile, err := cfg.profile(cfg.Active)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	a.settingsProfiles = cfg.profileNames()
	if len(a.settingsProfiles) == 0 {
		a.settingsProfiles = []string{"默认"}
	}
	a.settingsProfile = profile.Name
	a.applyConnectionProfile(profile)
}

func (a *app) applyConnectionProfile(profile clientProfile) {
	a.settingsBaseURL = profile.BaseURL
	a.settingsKeyFile = profile.ConfigKeyFile
	a.settingsAuthKey = ""
	a.settingsHasKey = strings.TrimSpace(profile.AdminAuthKey) != "" ||
		strings.TrimSpace(profile.ConfigKeyFile) != ""
}

func (a *app) selectConnectionProfile(name string) {
	path, err := a.resolveClientPath()
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	cfg, err := readClientConfigForEdit(path)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	current, err := cfg.profile(cfg.Active)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	if a.settingsProfile == cfg.Active && a.connectionProfileDirty(current) {
		a.settingsProfile = cfg.Active
		a.settingsErr = "当前环境有未保存的修改，请先保存"
		if a.win != nil {
			a.win.Invalidate()
		}
		return
	}
	profile, err := cfg.profile(name)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	if len(cfg.Profiles) > 0 && name != cfg.Active {
		cfg.Active = name
		if err := writeClientConfig(path, cfg); err != nil {
			a.settingsErr = err.Error()
			return
		}
	}
	a.settingsProfile = profile.Name
	a.applyConnectionProfile(profile)
	a.settingsErr = ""
	a.setActiveProfile(profile.Name)
	a.reload()
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *app) connectionProfileDirty(profile clientProfile) bool {
	return strings.TrimSpace(a.settingsBaseURL) != strings.TrimSpace(profile.BaseURL) ||
		strings.TrimSpace(a.settingsKeyFile) != strings.TrimSpace(profile.ConfigKeyFile) ||
		strings.TrimSpace(a.settingsAuthKey) != ""
}

func (a *app) addConnectionProfile() {
	name := strings.TrimSpace(a.settingsNewProfile)
	if name == "" {
		a.settingsErr = "请输入环境名称"
		return
	}
	path, err := a.resolveClientPath()
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	cfg, err := readClientConfigForEdit(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = clientConfig{}
	} else if err != nil {
		a.settingsErr = err.Error()
		return
	}
	if len(cfg.Profiles) == 0 {
		legacy, err := cfg.profile("")
		if err != nil {
			a.settingsErr = err.Error()
			return
		}
		cfg.Profiles = []clientProfile{legacy}
		cfg.BaseURL = ""
		cfg.AdminAuthKey = ""
		cfg.ConfigKeyFile = ""
	}
	for _, profile := range cfg.Profiles {
		if profile.Name == name {
			a.settingsErr = fmt.Sprintf("环境 %q 已存在", name)
			return
		}
	}
	current, err := cfg.profile(a.settingsProfile)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	profile := clientProfile{
		Name:          name,
		BaseURL:       strings.TrimSpace(a.settingsBaseURL),
		AdminAuthKey:  strings.TrimSpace(a.settingsAuthKey),
		ConfigKeyFile: strings.TrimSpace(a.settingsKeyFile),
	}
	if profile.AdminAuthKey == "" && profile.ConfigKeyFile == "" {
		profile.AdminAuthKey = current.AdminAuthKey
		profile.ConfigKeyFile = current.ConfigKeyFile
	}
	cfg.Profiles = append(cfg.Profiles, profile)
	cfg.Active = name
	if err := writeClientConfig(path, cfg); err != nil {
		a.settingsErr = err.Error()
		return
	}
	a.settingsProfiles = cfg.profileNames()
	a.settingsProfile = name
	a.settingsNewProfile = ""
	a.applyConnectionProfile(profile)
	a.settingsErr = ""
	a.setActiveProfile(name)
	a.reload()
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *app) deleteConnectionProfile() {
	path, err := a.resolveClientPath()
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	cfg, err := readClientConfigForEdit(path)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	if len(cfg.Profiles) <= 1 {
		a.settingsErr = "至少保留一个连接环境"
		return
	}
	name := a.settingsProfile
	next := cfg.Profiles[:0]
	for _, profile := range cfg.Profiles {
		if profile.Name != name {
			next = append(next, profile)
		}
	}
	cfg.Profiles = next
	if cfg.Active == name {
		cfg.Active = cfg.Profiles[0].Name
	}
	if err := writeClientConfig(path, cfg); err != nil {
		a.settingsErr = err.Error()
		return
	}
	profile, err := cfg.profile(cfg.Active)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	a.settingsProfiles = cfg.profileNames()
	a.settingsProfile = profile.Name
	a.applyConnectionProfile(profile)
	a.settingsErr = ""
	a.setActiveProfile(profile.Name)
	a.reload()
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *app) closeConnectionSettings() {
	a.settingsOpen = false
	a.settingsAuthKey = ""
	a.settingsErr = ""
}

func (a *app) saveConnectionSettings() {
	path, err := a.resolveClientPath()
	if err != nil {
		a.settingsErr = err.Error()
		return
	}

	cfg, err := readClientConfigForEdit(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = clientConfig{}
	} else if err != nil {
		a.settingsErr = err.Error()
		return
	}
	profileName := cfg.Active
	if a.settingsProfile != "" {
		profileName = a.settingsProfile
	}
	profile, err := cfg.profile(profileName)
	if err != nil {
		a.settingsErr = err.Error()
		return
	}

	keyValue := strings.TrimSpace(a.settingsAuthKey)
	baseURL := strings.TrimSpace(a.settingsBaseURL)
	keyFile := strings.TrimSpace(a.settingsKeyFile)
	profile.BaseURL = baseURL
	profile.ConfigKeyFile = keyFile
	if keyValue != "" {
		profile.AdminAuthKey = keyValue
	} else if keyFile != "" {
		profile.AdminAuthKey = ""
	}
	key, err := profile.authKey()
	if err != nil {
		a.settingsErr = err.Error()
		return
	}
	if _, err := api.New(baseURL, key); err != nil {
		a.settingsErr = err.Error()
		return
	}

	if len(cfg.Profiles) > 0 {
		for i := range cfg.Profiles {
			if cfg.Profiles[i].Name == profile.Name {
				cfg.Profiles[i] = profile
			}
		}
		cfg.Active = profile.Name
	} else {
		cfg.BaseURL = profile.BaseURL
		cfg.AdminAuthKey = profile.AdminAuthKey
		cfg.ConfigKeyFile = profile.ConfigKeyFile
	}
	if err := writeClientConfig(path, cfg); err != nil {
		a.settingsErr = err.Error()
		return
	}

	a.settingsOpen = false
	a.settingsBaseURL = baseURL
	a.settingsKeyFile = keyFile
	a.settingsAuthKey = ""
	a.settingsHasKey = strings.TrimSpace(profile.AdminAuthKey) != "" || keyFile != ""
	a.settingsErr = ""
	a.settingsPath = path
	a.setActiveProfile(profile.Name)
	a.reload()
	if a.win != nil {
		a.win.Invalidate()
	}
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
