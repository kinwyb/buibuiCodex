package views

import (
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/runtime"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
)

// AgentProfileItem Profile 切换按钮的展示信息。
type AgentProfileItem struct {
	ID   string
	Name string
}

// AgentPage 登录后的主页面状态。
type AgentPage struct {
	Session  *Session
	Profiles []AgentProfileItem
	Selected int
	Profile  *settings.Profile
	// Twin 数字分身 runner 配置，直接指向 app 的 settings.Settings 供表单绑定
	Twin           *settings.Settings
	ConnState      runtime.State
	Error          string
	Notice         string
	EditingEnabled bool
}

// AgentActions 主页面动作回调。
type AgentActions struct {
	Logout        func()
	SelectProfile func(index int)
	AddProfile    func()
	DeleteProfile func()
	SaveSettings  func()
	BrowseCodex   func()
	BrowseWorkDir func()
	BrowseBrowser func()
	Connect       func()
	Disconnect    func()
}

// RenderAgentPage 渲染登录后的主页面：连接状态 + Agent Profile 配置。
func RenderAgentPage(c *ui.Context, page AgentPage, actions AgentActions) {
	t := c.Theme()
	ui.Scroll(c).FillHeight().Children(func() {
		ui.Column(c).FillWidth().Padding(24).Gap(14).Children(func() {
			renderAgentHeader(c, page, actions)
			renderConnState(c, page, actions)
			renderProfileEditor(c, page, actions)
			renderTwinRunner(c, page, actions)
			if page.Error != "" {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 12).Radius(8).
					Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
					ui.Text(c, page.Error).FontSize(12).TextColor(t.Danger)
				})
			}
			if page.Notice != "" {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 12).Radius(8).
					Background(t.Success.Alpha(0.1)).Border(1, t.Success.Alpha(0.25)).Children(func() {
					ui.Text(c, page.Notice).FontSize(12).TextColor(t.Success)
				})
			}
		})
	})
}

func renderAgentHeader(c *ui.Context, page AgentPage, actions AgentActions) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, "Buibui 本机 Agent").FontSize(22).Bold()
			if page.Session != nil {
				ui.Textf(c, "已登录：%s · %s", page.Session.UserID, page.Session.ServerURL).
					FontSize(12).TextColor(t.TextMuted)
			}
		})
		ui.Spacer(c)
		if ui.Button(c, "退出登录").Clicked() && actions.Logout != nil {
			actions.Logout()
		}
	})
}

func renderConnState(c *ui.Context, page AgentPage, actions AgentActions) {
	t := c.Theme()
	st := page.ConnState
	switch {
	case st.Connected:
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Success.Alpha(0.1)).Border(1, t.Success.Alpha(0.25)).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "已连接服务端").Bold().TextColor(t.Success)
				for _, agent := range st.Agents {
					ui.Textf(c, "%s · %s", agent.AgentID, agent.Name).FontSize(12).TextColor(t.TextMuted)
				}
			})
			if ui.Button(c, "断开连接").Clicked() && actions.Disconnect != nil {
				actions.Disconnect()
			}
		})
	case st.Connecting:
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Warning.Alpha(0.1)).Border(1, t.Warning.Alpha(0.25)).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在连接服务端…").Bold()
			ui.Spacer(c)
			if ui.Button(c, "取消连接").Clicked() && actions.Disconnect != nil {
				actions.Disconnect()
			}
		})
	default:
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.TextMuted.Alpha(0.06)).Border(1, t.TextMuted.Alpha(0.2)).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "未连接服务端").Bold()
				if st.Error != "" {
					ui.Text(c, st.Error).FontSize(12).TextColor(t.Danger)
				}
			})
			if ui.PrimaryButton(c, "连接服务端").Clicked() && actions.Connect != nil {
				actions.Connect()
			}
		})
	}
}

func renderProfileEditor(c *ui.Context, page AgentPage, actions AgentActions) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "Agent Profile").FontSize(14).Bold()
			ui.Spacer(c)
			if page.EditingEnabled {
				if ui.Button(c, "新增 Profile").Clicked() && actions.AddProfile != nil {
					actions.AddProfile()
				}
				if ui.Button(c, "删除当前").Clicked() && actions.DeleteProfile != nil {
					actions.DeleteProfile()
				}
			}
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			for i, item := range page.Profiles {
				label := item.Name
				if label == "" {
					label = item.ID
				}
				if i == page.Selected {
					label = "● " + label
				}
				i := i
				if ui.Button(c, label).Clicked() && actions.SelectProfile != nil {
					actions.SelectProfile(i)
				}
			}
		})

		if page.Profile == nil {
			ui.Text(c, "没有可编辑的 Profile").FontSize(12).TextColor(t.TextMuted)
			return
		}
		ui.Column(c).Disabled(!page.EditingEnabled).Children(func() {
			ui.Form(c, func() {
				ui.Field(c, "Profile ID", func() {
					ui.TextInput(c, &page.Profile.ID).MinWidth(260).Placeholder("字母/数字/下划线/短横线")
				})
				ui.Field(c, "名称", func() {
					ui.TextInput(c, &page.Profile.Name).MinWidth(260)
				})
				ui.Field(c, "模型", func() {
					ui.TextInput(c, &page.Profile.Model).MinWidth(260).Placeholder("留空沿用本机 codex 配置")
				})
				ui.Field(c, "Codex 路径", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &page.Profile.CodexBin).MinWidth(260).Placeholder("codex")
						if ui.Button(c, "选择文件").Clicked() && actions.BrowseCodex != nil {
							actions.BrowseCodex()
						}
					})
				})
				ui.Field(c, "工作目录", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &page.Profile.WorkDir).MinWidth(260).Placeholder("默认用户 home 目录")
						if ui.Button(c, "选择目录").Clicked() && actions.BrowseWorkDir != nil {
							actions.BrowseWorkDir()
						}
					})
				})
				ui.Field(c, "说明（baseInstructions）", func() {
					ui.TextInput(c, &page.Profile.Description).MinWidth(260).Placeholder("可选")
				})
			})
			ui.Row(c).FillWidth().Children(func() {
				ui.Spacer(c)
				if ui.Button(c, "保存配置").Clicked() && actions.SaveSettings != nil {
					actions.SaveSettings()
				}
			})
		})
		if !page.EditingEnabled {
			ui.Text(c, "已连接时不可修改配置，请断开后编辑。").FontSize(12).TextColor(t.TextMuted)
		}
	})
}

func renderTwinRunner(c *ui.Context, page AgentPage, actions AgentActions) {
	t := c.Theme()
	cfg := page.Twin
	if cfg == nil {
		return
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, "数字分身").FontSize(14).Bold()
		ui.Text(c, "未启用时普通对话仍由本机 agent 执行；启用后没有 Web 页面执行器时由本机拉起页面。").
			FontSize(12).TextColor(t.TextMuted)
		ui.Column(c).FillWidth().Gap(8).Disabled(!page.EditingEnabled).Children(func() {
			ui.Checkbox(c, &cfg.RunnerEnabled, "启用数字分身（本机 runner 拉起页面执行器）")
			ui.Form(c, func() {
				ui.Field(c, "数字分身 Profile", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if ui.Button(c, twinProfileLabel("", cfg.TwinProfile)).Clicked() {
							cfg.TwinProfile = ""
						}
						for _, item := range page.Profiles {
							item := item
							label := item.Name
							if label == "" {
								label = item.ID
							}
							if item.ID == cfg.TwinProfile {
								label = "● " + label
							}
							if ui.Button(c, label).Clicked() {
								cfg.TwinProfile = item.ID
							}
						}
					})
				})
				ui.Field(c, "前端地址", func() {
					ui.TextInput(c, &cfg.FrontendURL).MinWidth(320).
						Placeholder("bodaWay 页面地址，如 http://127.0.0.1:5173")
				})
				ui.Field(c, "浏览器路径", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &cfg.BrowserPath).MinWidth(260).Placeholder("留空自动查找 Chrome/Chromium")
						if ui.Button(c, "选择浏览器").Clicked() && actions.BrowseBrowser != nil {
							actions.BrowseBrowser()
						}
					})
				})
				ui.Field(c, "页面窗口", func() {
					ui.Checkbox(c, &cfg.ShowWindow, "显示浏览器窗口（默认无头运行）")
				})
			})
		})
	})
}

func twinProfileLabel(id, selected string) string {
	label := "跟随默认 Profile"
	if selected == "" {
		return "● " + label
	}
	return label
}
