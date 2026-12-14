package views

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

// Actions 是原生界面触发的页面与配置操作。
type Actions struct {
	SetPage                 func(state.Page)
	Reload                  func()
	Environment             string
	Connection              ConnectionSettings
	OpenSettings            func()
	CloseSettings           func()
	SelectSettingsProfile   func(string)
	AddSettingsProfile      func()
	DeleteSettingsProfile   func()
	SaveSettings            func()
	ReloadAgents            func()
	SelectAgent             func(string)
	DiscardAgent            func()
	NewAgent                func()
	UpdateAgentDraft        func(state.AgentDraft)
	SaveAgent               func(state.AgentDraft)
	ActivateAgent           func()
	AgentSplit              *float32
	AgentList               *ui.ListState
	ReloadProviders         func()
	SelectProvider          func(string)
	DiscardProvider         func()
	NewProvider             func()
	UpdateProviderDraft     func(state.ProviderDraft)
	SaveProvider            func(state.ProviderDraft)
	ActivateProvider        func()
	ProviderSplit           *float32
	ProviderList            *ui.ListState
	ReloadMCP               func()
	SelectMCP               func(string)
	DiscardMCP              func()
	NewMCP                  func()
	UpdateMCPDraft          func(state.MCPDraft)
	SaveMCP                 func(state.MCPDraft)
	DeleteMCP               func()
	ActivateMCP             func()
	MCPSplit                *float32
	MCPList                 *ui.ListState
	ReloadMappings          func()
	SelectMapping           func(int)
	DiscardMapping          func()
	NewMapping              func()
	UpdateMappingDraft      func(state.MappingDraft)
	SaveMapping             func(state.MappingDraft)
	DeleteMapping           func()
	ActivateMapping         func()
	MappingSplit            *float32
	MappingList             *ui.ListState
	ReloadChannels          func()
	SetChannelTab           func(int)
	SelectWxComAccount      func(string)
	NewWxComAccount         func()
	DeleteWxComAccount      func(string)
	SelectBinding           func(int)
	NewBinding              func()
	DeleteBinding           func(int)
	UpdateChannelsDraft     func(state.ChannelsDraft)
	DiscardChannels         func()
	SaveChannels            func()
	ActivateChannels        func()
	ChannelSplit            *float32
	WxComList               *ui.ListState
	BindingList             *ui.ListState
	ReloadTasks             func()
	SelectTask              func(string)
	DiscardTask             func()
	NewTask                 func()
	UpdateTaskDraft         func(state.TaskDraft)
	UpdateTaskSessionFilter func(string, string)
	SearchTaskSessions      func()
	SaveTask                func(state.TaskDraft)
	DeleteTask              func()
	TaskSplit               *float32
	TaskList                *ui.ListState
	ReloadRuntime           func()
	UpdateRuntimeDraft      func(state.RuntimeDraft)
	DiscardRuntime          func()
	SaveRuntime             func()
	ActivateRuntime         func()
	ReloadHistory           func()
	SelectHistory           func(uint64)
	RequestHistory          func(uint64)
	CancelHistory           func()
	ActivateHistory         func()
	HistoryList             *ui.ListState
}

// Shell 构建 Sidebar、Toolbar 和当前页面。
func Shell(c *ui.Context, s state.Snapshot, actions Actions) {
	ui.Row(c).Fill().Children(func() {
		previous := s.Page
		page := previous
		if page == "" {
			page = state.PageOverview
		}
		sidebar(c, &page, actions.Environment, actions)
		s.Page = page
		if page != previous && actions.SetPage != nil {
			actions.SetPage(page)
		}
		ui.Column(c).Fill().Children(func() {
			toolbar(c, s, actions)
			ui.Divider(c).Margin(4, 12)
			if s.Err != "" {
				errorBanner(c, s, actions.Reload)
			}
			if s.Loading {
				loadingRow(c)
			}
			pageContent := func() {
				switch s.Page {
				case state.PageAgents:
					agentsPage(c, s.Agents, actions)
				case state.PageProviders:
					providersPage(c, s.Providers, actions)
				case state.PageMCP:
					mcpPage(c, s.MCP, actions)
				case state.PageMappings:
					mappingsPage(c, s.Mappings, actions)
				case state.PageChannels:
					channelsPage(c, s.Channels, actions)
				case state.PageTasks:
					tasksPage(c, s.Tasks, actions)
				case state.PageRuntime:
					runtimePage(c, s.Runtime, actions)
				case state.PageHistory:
					historyPage(c, s.History, actions)
				default:
					overviewPage(c, s.Overview)
				}
			}
			switch s.Page {
			case state.PageAgents, state.PageProviders, state.PageMCP, state.PageMappings, state.PageChannels, state.PageTasks, state.PageHistory:
				ui.Column(c).FillWidth().Grow(1).Padding(26, 30).Gap(20).Children(pageContent)
			default:
				ui.Scroll(c).FillWidth().Grow(1).Children(func() {
					ui.Column(c).FillWidth().Padding(26, 30).Gap(20).Children(pageContent)
				})
			}
		})
	})
	connectionDialog(c, actions.Connection, actions)
}

func sidebar(c *ui.Context, page *state.Page, environment string, actions Actions) {
	t := c.Theme()
	ui.Column(c).Width(222).FillHeight().Background(t.Surface).Children(func() {
		ui.Row(c).Padding(14, 18).Gap(9).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconOverview).Size(18, 18).TextColor(t.Accent)
			ui.Text(c, "Buibui Config").Bold()
			ui.Spacer(c)
			if environment != "" {
				ui.Row(c).Padding(3, 8).Radius(6).Background(t.Accent.Alpha(0.12)).Children(func() {
					ui.Text(c, environment).FontSize(11).TextColor(t.Accent).
						SingleLine().Ellipsis("…").MaxWidth(72).Tooltip(environment)
				})
			}
		})
		ui.Divider(c).Margin(4, 12)
		selected := string(*page)
		nav := ui.Sidebar(c, &selected, func() {
			ui.SidebarSection(c, "配置", nil, func() {
				ui.SidebarItem(c, string(state.PageOverview), iconOverview, "概览")
				ui.SidebarItem(c, string(state.PageAgents), iconAgent, "Agent")
				ui.SidebarItem(c, string(state.PageProviders), iconProvider, "Provider")
				ui.SidebarItem(c, string(state.PageMCP), iconMCP, "MCP")
				ui.SidebarItem(c, string(state.PageMappings), iconSettings, "用户映射")
				ui.SidebarItem(c, string(state.PageChannels), iconChannel, "Channel")
				ui.SidebarItem(c, string(state.PageTasks), iconTask, "定时任务")
				ui.SidebarItem(c, string(state.PageRuntime), iconRuntime, "运行参数")
				ui.SidebarItem(c, string(state.PageHistory), iconHistory, "发布历史")
			})
		}).Grow(1).Label("配置模块")
		nav.Changed()
		*page = state.Page(selected)
		ui.Divider(c).Margin(6, 12)
		ui.Column(c).Padding(10, 12).Gap(8).Children(func() {
			ui.Text(c, "服务连接").FontSize(11).TextColor(t.TextMuted)
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconSettings).Size(15, 15).TextColor(t.TextMuted)
				if ui.Button(c, "连接设置").Clicked() && actions.OpenSettings != nil {
					actions.OpenSettings()
				}
			})
		})
	})
}

func toolbar(c *ui.Context, s state.Snapshot, actions Actions) {
	t := c.Theme()
	if s.Page == state.PageTasks {
		tasksToolbar(c, s, actions)
		return
	}
	active, running, loaded, waitingRestart := revisionState(s)
	dirty, candidate := modulePublishState(s)
	reload := actions.Reload
	switch s.Page {
	case state.PageAgents:
		reload = actions.ReloadAgents
	case state.PageProviders:
		reload = actions.ReloadProviders
	case state.PageMCP:
		reload = actions.ReloadMCP
	case state.PageMappings:
		reload = actions.ReloadMappings
	case state.PageChannels:
		reload = actions.ReloadChannels
	case state.PageRuntime:
		reload = actions.ReloadRuntime
	case state.PageHistory:
		reload = actions.ReloadHistory
	}
	ui.Toolbar(c, func() {
		ui.Text(c, "配置管理").Bold()
		ui.Text(c, "·").TextColor(t.TextMuted)
		ui.Text(c, "active "+revision(loaded, active)).TextColor(t.TextMuted)
		ui.Text(c, "·").TextColor(t.TextMuted)
		ui.Text(c, "running "+revision(loaded, running)).TextColor(t.TextMuted)
		if dirty {
			ui.Text(c, "未保存").Bold().TextColor(t.Warning)
		}
		if candidate != 0 {
			ui.Text(c, "候选 v"+strconv.FormatUint(candidate, 10)).Bold()
			ui.Text(c, "待激活").TextColor(t.Warning)
		}
		if loaded {
			if waitingRestart {
				ui.Text(c, "待重启").Bold().TextColor(t.Warning)
			} else {
				ui.Text(c, "已同步").TextColor(t.Success)
			}
		} else {
			ui.Text(c, "状态未知").TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		disabled := s.Loading
		switch s.Page {
		case state.PageAgents:
			disabled = disabled || s.Agents.Loading || s.Agents.Busy || s.Agents.Dirty
		case state.PageProviders:
			disabled = disabled || s.Providers.Loading || s.Providers.Busy || s.Providers.Dirty
		case state.PageMCP:
			disabled = disabled || s.MCP.Loading || s.MCP.Busy || s.MCP.Dirty
		case state.PageMappings:
			disabled = disabled || s.Mappings.Loading || s.Mappings.Busy || s.Mappings.Dirty
		case state.PageChannels:
			disabled = disabled || s.Channels.Loading || s.Channels.Busy || s.Channels.Dirty
		case state.PageRuntime:
			disabled = disabled || s.Runtime.Loading || s.Runtime.Busy || s.Runtime.Dirty
		case state.PageHistory:
			disabled = disabled || s.History.Loading || s.History.Busy
		}
		if ui.Button(c, "刷新").Disabled(disabled).Clicked() && reload != nil {
			reload()
		}
	}).FillWidth().Padding(8, 18).Label("版本与发布状态")
}

func tasksToolbar(c *ui.Context, s state.Snapshot, actions Actions) {
	t := c.Theme()
	ui.Toolbar(c, func() {
		ui.Text(c, "定时任务").Bold()
		ui.Text(c, "·").TextColor(t.TextMuted)
		ui.Text(c, "修改后立即生效").TextColor(t.TextMuted)
		if s.Tasks.Loaded {
			ui.Text(c, "·").TextColor(t.TextMuted)
			ui.Textf(c, "%d 个任务", len(s.Tasks.Tasks)).TextColor(t.TextMuted)
		}
		if s.Tasks.Dirty {
			ui.Text(c, "未保存").Bold().TextColor(t.Warning)
		}
		ui.Spacer(c)
		disabled := s.Tasks.Loading || s.Tasks.Busy || s.Tasks.Dirty
		if ui.Button(c, "刷新").Disabled(disabled).Clicked() && actions.ReloadTasks != nil {
			actions.ReloadTasks()
		}
	}).FillWidth().Padding(8, 18).Label("定时任务状态")
}

func revisionState(s state.Snapshot) (active, running uint64, loaded, pending bool) {
	switch {
	case s.Page == state.PageAgents && s.Agents.Loaded:
		return s.Agents.ActiveRevision,
			s.Agents.RunningRevision,
			true,
			s.Agents.PendingRestart || s.Agents.ActiveRevision != s.Agents.RunningRevision
	case s.Page == state.PageProviders && s.Providers.Loaded:
		return s.Providers.ActiveRevision,
			s.Providers.RunningRevision,
			true,
			s.Providers.PendingRestart || s.Providers.ActiveRevision != s.Providers.RunningRevision
	case s.Page == state.PageMCP && s.MCP.Loaded:
		return s.MCP.ActiveRevision,
			s.MCP.RunningRevision,
			true,
			s.MCP.PendingRestart || s.MCP.ActiveRevision != s.MCP.RunningRevision
	case s.Page == state.PageMappings && s.Mappings.Loaded:
		return s.Mappings.ActiveRevision,
			s.Mappings.RunningRevision,
			true,
			s.Mappings.PendingRestart || s.Mappings.ActiveRevision != s.Mappings.RunningRevision
	case s.Page == state.PageChannels && s.Channels.Loaded:
		return s.Channels.ActiveRevision,
			s.Channels.RunningRevision,
			true,
			s.Channels.PendingRestart || s.Channels.ActiveRevision != s.Channels.RunningRevision
	case s.Page == state.PageRuntime && s.Runtime.Loaded:
		return s.Runtime.ActiveRevision,
			s.Runtime.RunningRevision,
			true,
			s.Runtime.PendingRestart || s.Runtime.ActiveRevision != s.Runtime.RunningRevision
	case s.Page == state.PageHistory && s.History.Loaded:
		return s.History.ActiveRevision,
			s.History.RunningRevision,
			true,
			s.History.PendingRestart || s.History.ActiveRevision != s.History.RunningRevision
	}
	return s.Overview.ActiveRevision,
		s.Overview.RunningRevision,
		s.Overview.RuntimeLoaded,
		pendingRestart(s.Overview)
}

func modulePublishState(s state.Snapshot) (dirty bool, candidate uint64) {
	switch s.Page {
	case state.PageAgents:
		return s.Agents.Dirty, s.Agents.CandidateRevision
	case state.PageProviders:
		return s.Providers.Dirty, s.Providers.CandidateRevision
	case state.PageMCP:
		return s.MCP.Dirty, s.MCP.CandidateRevision
	case state.PageMappings:
		return s.Mappings.Dirty, s.Mappings.CandidateRevision
	case state.PageChannels:
		return s.Channels.Dirty, s.Channels.CandidateRevision
	case state.PageRuntime:
		return s.Runtime.Dirty, s.Runtime.CandidateRevision
	case state.PageTasks:
		return s.Tasks.Dirty, 0
	default:
		return false, 0
	}
}

func overviewPage(c *ui.Context, o api.Overview) {
	t := c.Theme()
	ui.Text(c, "概览").FontSize(26).Bold()
	ui.Text(c, "配置版本与运行状态").TextColor(t.TextMuted)

	if pendingRestart(o) {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(14, 16).Radius(8).
			Background(t.Warning.Alpha(0.12)).Border(1, t.Warning.Alpha(0.35)).Children(func() {
			ui.Icon(c, iconWarning).Size(19, 19).TextColor(t.Warning)
			ui.Column(c).Gap(2).Children(func() {
				ui.Text(c, "配置已激活，等待业务服务重启").Bold()
				ui.Textf(c, "active v%d 与 running v%d 不一致，重启后生效。", o.ActiveRevision, o.RunningRevision).
					TextColor(t.TextMuted)
			})
		})
	}

	ui.Text(c, "版本状态").FontSize(13).Bold().TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
		metric(c, "active revision", versionValue(o.RuntimeLoaded, o.ActiveRevision), "active-revision")
		metric(c, "running revision", versionValue(o.RuntimeLoaded, o.RunningRevision), "running-revision")
		status := "状态未知"
		hint := "尚未读取运行状态"
		if o.RuntimeLoaded {
			if pendingRestart(o) {
				status = "待重启"
				hint = "active revision 与 running revision 不一致"
			} else {
				status = "已同步"
				hint = "running revision 已是最新"
			}
		}
		metricWithHint(c, "待重启状态", status, hint, "restart-status")
	})

	ui.Text(c, "配置数量").FontSize(13).Bold().TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
		countMetric(c, "Agent", o.ConfigLoaded, o.AgentCount, "agent-count")
		countMetric(c, "Provider", o.ConfigLoaded, o.ProviderCount, "provider-count")
		countMetric(c, "MCP", o.ConfigLoaded, o.MCPCount, "mcp-count")
		countMetric(c, "已启用 Channel", o.ConfigLoaded, o.EnabledChannelCount, "channel-count")
	})
}

func metric(c *ui.Context, label, value, testLabel string) {
	metricWithHint(c, label, value, "", testLabel)
}

func metricWithHint(c *ui.Context, label, value, hint, testLabel string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Padding(15, 16).Gap(5).Radius(8).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, value).FontSize(24).Bold().SingleLine()
		if hint != "" {
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted)
		}
	}).Label(label + ": " + value + " " + testLabel)
}

func countMetric(c *ui.Context, label string, loaded bool, count int, testLabel string) {
	value := "—"
	if loaded {
		value = strconv.Itoa(count)
	}
	metric(c, label, value, testLabel)
}

func agentsPage(c *ui.Context, page state.AgentPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "Agent 配置").FontSize(26).Bold()
			ui.Text(c, "编辑、保存候选版本并显式激活").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if page.Dirty {
			if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardAgent != nil {
				actions.DiscardAgent()
			}
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadAgents != nil {
			actions.ReloadAgents()
		}
		if ui.PrimaryButton(c, "新增 Agent").Disabled(!page.Loaded || page.Loading || page.Busy || page.Dirty).Clicked() && actions.NewAgent != nil {
			actions.NewAgent()
		}
	})

	if page.Err != "" {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
			ui.Icon(c, iconWarning).Size(18, 18).TextColor(t.Danger)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "Agent 配置操作失败").Bold()
				ui.Text(c, page.Err).FontSize(12).TextColor(t.TextMuted)
				for _, field := range page.FieldErrors {
					ui.Textf(c, "%s: %s", field.Path, field.Message).FontSize(12).TextColor(t.Danger)
				}
			})
		})
	}
	if page.Notice != "" {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 14).Radius(8).
			Background(t.Success.Alpha(0.1)).Border(1, t.Success.Alpha(0.25)).Children(func() {
			ui.Text(c, page.Notice).Bold().TextColor(t.Success)
		})
	}

	if page.Loading && !page.Loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在读取 Agent 配置").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取 Agent 配置").Bold()
			ui.Text(c, "点击重新读取后加载当前 active revision。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	split := moduleSplit(c, actions.AgentSplit, 520)
	ui.Split(c, split, func() {
		agentListPanel(c, page, actions)
	}, func() {
		agentInspector(c, page, actions)
	}).FillWidth().Grow(1).MinHeight(260).Disabled(page.Busy)
}

func moduleSplit(c *ui.Context, preferred *float32, fallback float32) *float32 {
	value := fallback
	if preferred != nil {
		value = *preferred
	}
	if width, _ := c.Size(); width > 0 {
		if maxLeft := width - 222 - 52 - 240; maxLeft > 0 && value > maxLeft {
			value = maxLeft
		}
	}
	if preferred != nil {
		*preferred = value
		return preferred
	}
	return &value
}

func agentListPanel(c *ui.Context, page state.AgentPage, actions Actions) {
	t := c.Theme()
	ui.Column(c).FillHeight().Gap(10).Padding(0, 18, 0, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Agent 列表").FontSize(14).Bold()
			ui.Spacer(c)
			ui.Textf(c, "%d 个", len(page.Agents)).FontSize(12).TextColor(t.TextMuted)
		})

		selected := -1
		for i, agent := range page.Agents {
			if agent.Name == page.Selected {
				selected = i
				break
			}
		}
		list := actions.AgentList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(page.Agents) {
				return ""
			}
			return page.Agents[row].Name
		}
		columns := []ui.TableColumn{
			{Title: "名称", Width: 100, MinWidth: 90},
			{Title: "默认", Width: 50, MinWidth: 46},
			{Title: "Provider", Width: 82, MinWidth: 72},
			{Title: "模型", MinWidth: 80},
			{Title: "MCP", Width: 58, MinWidth: 52, Align: ui.End},
			{Title: "记忆", Width: 58, MinWidth: 52},
		}
		table := ui.Table(c, list, columns, len(page.Agents), func(row, col int) {
			agent := page.Agents[row]
			switch col {
			case 0:
				ui.Text(c, agent.Name).SingleLine()
			case 1:
				if page.DefaultAgent == agent.Name {
					ui.Text(c, "默认").Bold().TextColor(t.Accent)
				} else {
					ui.Text(c, "—").TextColor(t.TextMuted)
				}
			case 2:
				if agent.Provider == "" {
					ui.Text(c, "（默认）").TextColor(t.TextMuted)
				} else {
					ui.Text(c, agent.Provider).SingleLine()
				}
			case 3:
				if agent.Model == "" {
					ui.Text(c, "继承").TextColor(t.TextMuted)
				} else {
					ui.Text(c, agent.Model).SingleLine()
				}
			case 4:
				if len(agent.MCP) == 0 {
					ui.Text(c, "全部")
				} else {
					ui.Textf(c, "%d", len(agent.MCP))
				}
			case 5:
				if agent.EnableMemory {
					ui.Text(c, "开").TextColor(t.Success)
				} else {
					ui.Text(c, "关").TextColor(t.TextMuted)
				}
			}
		}).Grow(1).Label("Agent 列表").Disabled(page.Busy || page.Dirty)
		if table.Changed() && selected >= 0 && selected < len(page.Agents) && actions.SelectAgent != nil {
			actions.SelectAgent(page.Agents[selected].Name)
		}
	})
}

func agentInspector(c *ui.Context, page state.AgentPage, actions Actions) {
	t := c.Theme()
	draft := page.Draft
	if !draft.New && draft.OriginalName == "" {
		ui.Column(c).FillHeight().Center().Gap(8).Padding(0, 0, 0, 18).Children(func() {
			ui.Text(c, "选择 Agent 开始编辑").Bold()
			ui.Text(c, "也可以新增一个 Agent。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	update := func() {
		if actions.UpdateAgentDraft != nil {
			actions.UpdateAgentDraft(draft)
		}
	}

	ui.Column(c).FillHeight().Children(func() {
		ui.Scroll(c).FillWidth().Grow(1).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 0, 0, 18).Gap(14).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					if draft.New {
						ui.Text(c, "新增 Agent").FontSize(18).Bold()
					} else {
						ui.Text(c, "编辑 "+draft.OriginalName).FontSize(18).Bold()
					}
					ui.Spacer(c)
					if page.CandidateRevision != 0 {
						ui.Badge(c, "候选 v"+strconv.FormatUint(page.CandidateRevision, 10))
					}
				})

				ui.Form(c, func() {
					ui.Field(c, "名称", func() {
						ui.TextInput(c, &draft.Name).ReadOnly(!draft.New).OnChange(update)
					})
					ui.Field(c, "描述", func() {
						ui.TextArea(c, &draft.Description).Lines(3, 4).OnChange(update)
					})
					ui.Field(c, "Provider", func() {
						ui.Combobox(c, &draft.Provider, page.ProviderOptions).OnChange(update)
					})
					ui.Field(c, "模型", func() {
						ui.TextInput(c, &draft.Model).Label("Agent 模型").OnChange(update)
					})
					ui.Field(c, "Docker 镜像", func() {
						ui.TextInput(c, &draft.DockerImage).OnChange(update)
					})
					ui.Field(c, "记忆", func() {
						ui.Switch(c, &draft.EnableMemory).OnChange(update)
					})
					ui.Field(c, "默认 Agent", func() {
						ui.Checkbox(c, &draft.IsDefault, "设为默认").OnChange(update)
					})
					ui.Field(c, "MCP", func() {
						options := append([]string(nil), page.MCPOptions...)
						if len(options) == 0 {
							ui.Text(c, "当前配置中没有 MCP").FontSize(12).TextColor(t.TextMuted)
							return
						}
						ui.Checkbox(c, &draft.UseAllMCP, "使用全部已启用 MCP").OnChange(func() {
							switch {
							case draft.UseAllMCP:
								draft.MCP = nil
							case len(draft.MCP) == 0:
								draft.MCP = append([]string(nil), page.MCPOptions...)
							}
							update()
						})
						if draft.UseAllMCP {
							ui.Text(c, "新 Agent 默认继承全部已启用 MCP。").FontSize(12).TextColor(t.TextMuted)
							return
						}
						ui.Column(c).Gap(4).Children(func() {
							for _, name := range options {
								selected := slices.Contains(draft.MCP, name)
								option := name
								ui.Checkbox(c, &selected, option).OnChange(func() {
									draft.MCP = toggleStrings(draft.MCP, option, selected)
									if len(draft.MCP) == 0 {
										draft.UseAllMCP = true
									}
									update()
								})
							}
						})
					})
					ui.Field(c, "发布备注", func() {
						ui.TextInput(c, &draft.Note).Placeholder("说明本次修改").OnChange(update)
					})
				})

				if page.CandidateRevision != 0 {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(10, 12).Radius(8).
						Background(t.Warning.Alpha(0.1)).Border(1, t.Warning.Alpha(0.25)).Children(func() {
						ui.Column(c).Gap(2).Children(func() {
							ui.Text(c, fmt.Sprintf("候选 v%d 已保存，尚未激活。", page.CandidateRevision)).Bold()
							ui.Text(c, "激活后 active 更新，running 保持不变直到服务重启。").FontSize(12).TextColor(t.TextMuted)
						})
					})
				}
			})
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(12, 0, 0, 18).Children(func() {
			if page.Busy {
				ui.Spinner(c).Size(16, 16)
				ui.Text(c, "正在提交").FontSize(12).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			activate := ui.Button(c, "激活候选").Disabled(page.Busy || page.CandidateRevision == 0 || page.Dirty)
			if activate.Clicked() && actions.ActivateAgent != nil {
				actions.ActivateAgent()
			}
			if ui.PrimaryButton(c, "保存候选").Disabled(page.Busy).Clicked() && actions.SaveAgent != nil {
				update()
				actions.SaveAgent(draft)
			}
		})
	})
}

func toggleStrings(values []string, name string, selected bool) []string {
	result := append([]string(nil), values...)
	index := slices.Index(result, name)
	if selected && index < 0 {
		return append(result, name)
	}
	if !selected && index >= 0 {
		return append(result[:index], result[index+1:]...)
	}
	return result
}

func modulePlaceholder(c *ui.Context, title, label string) {
	t := c.Theme()
	ui.Text(c, title).FontSize(26).Bold()
	ui.Text(c, "配置模块将在后续版本开放").TextColor(t.TextMuted).Label(label)
}

func errorBanner(c *ui.Context, s state.Snapshot, reload func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 18).
		Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
		ui.Icon(c, iconWarning).Size(18, 18).TextColor(t.Danger)
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Text(c, "读取配置失败").Bold()
			ui.Text(c, s.Err).FontSize(12).TextColor(t.TextMuted)
		})
		if ui.Button(c, "重试").Disabled(s.Loading).Clicked() && reload != nil {
			reload()
		}
	})
}

func loadingRow(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Padding(6, 18).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Spinner(c).Size(16, 16)
		ui.Text(c, "正在读取配置与运行状态").FontSize(12).TextColor(t.TextMuted)
	})
}

func revision(loaded bool, value uint64) string {
	if !loaded {
		return "—"
	}
	return "v" + strconv.FormatUint(value, 10)
}

func versionValue(loaded bool, value uint64) string {
	if !loaded {
		return "—"
	}
	return "v" + strconv.FormatUint(value, 10)
}

func pendingRestart(o api.Overview) bool {
	return o.RuntimeLoaded && (o.PendingRestart || o.ActiveRevision != o.RunningRevision)
}
