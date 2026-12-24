package views

import (
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/runtime"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
)

// Page 登录后主界面的页面标识。
type Page string

const (
	PageAgent Page = "agent" // Agent 配置
	PageTwin  Page = "twin"  // 数字分身配置
	PageLog   Page = "log"   // 运行日志
)

// MainState 登录后主界面的渲染状态。
type MainState struct {
	Session *Session
	Page    Page
	// Profiles、Selected、Profile 是 Agent 配置页的状态。
	Profiles []AgentProfileItem
	Selected int
	Profile  *settings.Profile
	// Twin 数字分身 runner 配置，直接指向 app 的 settings.Settings 供表单绑定
	Twin           *settings.Settings
	ConnState      runtime.State
	Logs           []LogEntry // 日志页展示的日志（时间正序，最新在末尾）
	Error          string
	Notice         string
	EditingEnabled bool
}

// MainActions 主界面动作回调。
type MainActions struct {
	SetPage        func(Page)
	Logout         func()
	SelectProfile  func(index int)
	AddProfile     func()
	DeleteProfile  func()
	SaveSettings   func()
	BrowseCodex    func()
	BrowseWorkDir  func()
	BrowseSkillDir func()
	BrowseBrowser  func()
	Connect        func()
	Disconnect     func()
	ClearLogs      func()
}

// RenderMain 渲染登录后的主界面：左侧导航 + 右侧配置页。
func RenderMain(c *ui.Context, s MainState, actions MainActions) {
	ui.Row(c).Fill().Children(func() {
		renderSidebar(c, s, actions)
		ui.Column(c).Fill().Children(func() {
			renderToolbar(c, s, actions)
			ui.Divider(c).Margin(4, 12)
			renderBanners(c, s)
			ui.Scroll(c).FillWidth().Grow(1).Children(func() {
				ui.Column(c).FillWidth().Padding(26, 30).Gap(20).Children(func() {
					switch s.Page {
					case PageTwin:
						renderTwinPage(c, s, actions)
					case PageLog:
						renderLogPage(c, s, actions)
					default:
						renderAgentPage(c, s, actions)
					}
				})
			})
		})
	})
}

func renderSidebar(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	ui.Column(c).Width(222).FillHeight().Background(t.Surface).Children(func() {
		ui.Row(c).Padding(14, 18).Gap(9).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAgent).Size(18, 18).TextColor(t.Accent)
			ui.Text(c, "Buibui 本机 Agent").Bold()
		})
		ui.Divider(c).Margin(4, 12)
		selected := string(s.Page)
		nav := ui.Sidebar(c, &selected, func() {
			ui.SidebarSection(c, "配置", nil, func() {
				ui.SidebarItem(c, string(PageAgent), iconAgent, "Agent 配置")
				ui.SidebarItem(c, string(PageTwin), iconTwin, "数字分身")
			})
			ui.SidebarSection(c, "诊断", nil, func() {
				ui.SidebarItem(c, string(PageLog), iconLog, "日志")
			})
		}).Grow(1).Label("配置模块")
		if nav.Changed() && actions.SetPage != nil {
			actions.SetPage(Page(selected))
		}
		ui.Divider(c).Margin(6, 12)
		renderConnPanel(c, s, actions)
		ui.Divider(c).Margin(6, 12)
		renderSessionPanel(c, s, actions)
	})
}

func renderToolbar(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	title, desc := "Agent 配置", "管理本机执行 agent 的 Profile"
	switch s.Page {
	case PageTwin:
		title, desc = "数字分身", "没有在线 Web 执行器时由本机拉起页面执行器"
	case PageLog:
		title, desc = "日志", "本机 agent 事件与运行日志，最新在上"
	}
	ui.Toolbar(c, func() {
		ui.Text(c, title).Bold()
		ui.Text(c, "·").TextColor(t.TextMuted)
		ui.Text(c, desc).TextColor(t.TextMuted)
		ui.Spacer(c)
		if s.Page == PageLog {
			if ui.Button(c, "清空日志").Disabled(len(s.Logs) == 0).Clicked() && actions.ClearLogs != nil {
				actions.ClearLogs()
			}
			return
		}
		if ui.Button(c, "保存配置").Disabled(!s.EditingEnabled).Clicked() && actions.SaveSettings != nil {
			actions.SaveSettings()
		}
	}).FillWidth().Padding(8, 18).Label("页面操作")
}

func renderBanners(c *ui.Context, s MainState) {
	t := c.Theme()
	if s.Error != "" {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 18).
			Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
			ui.Text(c, s.Error).FontSize(12).TextColor(t.Danger)
		})
	}
	if s.Notice != "" {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 18).
			Background(t.Success.Alpha(0.1)).Border(1, t.Success.Alpha(0.25)).Children(func() {
			ui.Text(c, s.Notice).FontSize(12).TextColor(t.Success)
		})
	}
}

func renderConnPanel(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	st := s.ConnState
	ui.Column(c).FillWidth().Padding(4, 18).Gap(8).Children(func() {
		ui.Text(c, "服务连接").FontSize(11).TextColor(t.TextMuted)
		switch {
		case st.Connected:
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "●").FontSize(10).TextColor(t.Success)
				ui.Text(c, "已连接服务端").FontSize(12).Bold().TextColor(t.Success)
			})
			for _, agent := range st.Agents {
				ui.Column(c).Gap(1).Children(func() {
					if agent.Name != "" {
						ui.Text(c, agent.Name).FontSize(12).SingleLine()
					}
					ui.Text(c, agent.AgentID).FontSize(11).TextColor(t.TextMuted).SingleLine()
				})
			}
			if ui.Button(c, "断开连接").FillWidth().Clicked() && actions.Disconnect != nil {
				actions.Disconnect()
			}
		case st.Connecting:
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(14, 14)
				ui.Text(c, "正在连接服务端…").FontSize(12).Bold()
			})
			if ui.Button(c, "取消连接").FillWidth().Clicked() && actions.Disconnect != nil {
				actions.Disconnect()
			}
		default:
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "○").FontSize(10).TextColor(t.TextMuted)
				ui.Text(c, "未连接服务端").FontSize(12).Bold()
			})
			if st.Error != "" {
				ui.Text(c, st.Error).FontSize(11).TextColor(t.Danger)
			}
			if ui.PrimaryButton(c, "连接服务端").FillWidth().Clicked() && actions.Connect != nil {
				actions.Connect()
			}
		}
	})
}

func renderSessionPanel(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(4, 18, 14, 18).Gap(8).Children(func() {
		if s.Session != nil {
			ui.Textf(c, "已登录：%s", s.Session.UserID).FontSize(12).Bold()
			ui.Text(c, s.Session.ServerURL).FontSize(11).TextColor(t.TextMuted).
				SingleLine().Ellipsis("…").Tooltip(s.Session.ServerURL)
		}
		if ui.Button(c, "退出登录").FillWidth().Clicked() && actions.Logout != nil {
			actions.Logout()
		}
	})
}
