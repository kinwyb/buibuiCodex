package views

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/api"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/state"
)

// Shell 构建 Sidebar、Toolbar 和当前页面。
func Shell(c *ui.Context, s state.Snapshot, setPage func(state.Page), reload func()) {
	ui.Row(c).Fill().Children(func() {
		previous := s.Page
		page := previous
		if page == "" {
			page = state.PageOverview
		}
		sidebar(c, &page)
		s.Page = page
		if page != previous && setPage != nil {
			setPage(page)
		}
		ui.Column(c).Fill().Children(func() {
			toolbar(c, s, reload)
			ui.Divider(c)
			if s.Err != "" {
				errorBanner(c, s, reload)
			}
			if s.Loading {
				loadingRow(c)
			}
			ui.Scroll(c).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(26, 30).Gap(20).Children(func() {
					switch s.Page {
					case state.PageAgents:
						modulePlaceholder(c, "Agent", "Agent 配置模块")
					case state.PageProviders:
						modulePlaceholder(c, "Provider", "Provider 配置模块")
					case state.PageMCP:
						modulePlaceholder(c, "MCP", "MCP 配置模块")
					case state.PageChannels:
						modulePlaceholder(c, "Channel", "Channel 配置模块")
					case state.PageRuntime:
						modulePlaceholder(c, "运行参数", "运行参数配置模块")
					case state.PageHistory:
						modulePlaceholder(c, "发布历史", "发布历史模块")
					default:
						overviewPage(c, s.Overview)
					}
				})
			})
		})
	})
}

func sidebar(c *ui.Context, page *state.Page) {
	t := c.Theme()
	ui.Column(c).Width(222).FillHeight().Background(t.Surface).Children(func() {
		ui.Row(c).Padding(14, 18).Gap(9).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconOverview).Size(18, 18).TextColor(t.Accent)
			ui.Text(c, "Buibui Config").Bold()
		})
		ui.Divider(c)
		selected := string(*page)
		nav := ui.Sidebar(c, &selected, func() {
			ui.SidebarSection(c, "配置", nil, func() {
				ui.SidebarItem(c, string(state.PageOverview), iconOverview, "概览")
				ui.SidebarItem(c, string(state.PageAgents), iconAgent, "Agent")
				ui.SidebarItem(c, string(state.PageProviders), iconProvider, "Provider")
				ui.SidebarItem(c, string(state.PageMCP), iconMCP, "MCP")
				ui.SidebarItem(c, string(state.PageChannels), iconChannel, "Channel")
				ui.SidebarItem(c, string(state.PageRuntime), iconRuntime, "运行参数")
				ui.SidebarItem(c, string(state.PageHistory), iconHistory, "发布历史")
			})
		}).Grow(1).Label("配置模块")
		nav.Changed()
		*page = state.Page(selected)
	})
}

func toolbar(c *ui.Context, s state.Snapshot, reload func()) {
	t := c.Theme()
	ui.Toolbar(c, func() {
		ui.Text(c, "配置管理").Bold()
		ui.Text(c, "·").TextColor(t.TextMuted)
		ui.Text(c, "active "+revision(s.Overview.RuntimeLoaded, s.Overview.ActiveRevision)).TextColor(t.TextMuted)
		ui.Text(c, "·").TextColor(t.TextMuted)
		ui.Text(c, "running "+revision(s.Overview.RuntimeLoaded, s.Overview.RunningRevision)).TextColor(t.TextMuted)
		if s.Overview.RuntimeLoaded {
			if pendingRestart(s.Overview) {
				ui.Text(c, "待重启").Bold().TextColor(t.Warning)
			} else {
				ui.Text(c, "已同步").TextColor(t.Success)
			}
		} else {
			ui.Text(c, "状态未知").TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		if ui.Button(c, "刷新").Disabled(s.Loading).Clicked() && reload != nil {
			reload()
		}
	}).FillWidth().Padding(8, 18).Label("版本与发布状态")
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
	ui.Row(c).Gap(12).Wrap().Children(func() {
		metric(c, "active revision", versionValue(o.RuntimeLoaded, o.ActiveRevision), 190, "active-revision")
		metric(c, "running revision", versionValue(o.RuntimeLoaded, o.RunningRevision), 190, "running-revision")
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
		metricWithHint(c, "待重启状态", status, hint, 250, "restart-status")
	})

	ui.Text(c, "配置数量").FontSize(13).Bold().TextColor(t.TextMuted)
	ui.Row(c).Gap(12).Wrap().Children(func() {
		countMetric(c, "Agent", o.ConfigLoaded, o.AgentCount, "agent-count")
		countMetric(c, "Provider", o.ConfigLoaded, o.ProviderCount, "provider-count")
		countMetric(c, "MCP", o.ConfigLoaded, o.MCPCount, "mcp-count")
		countMetric(c, "已启用 Channel", o.ConfigLoaded, o.EnabledChannelCount, "channel-count")
	})
}

func metric(c *ui.Context, label, value string, width float32, testLabel string) {
	metricWithHint(c, label, value, "", width, testLabel)
}

func metricWithHint(c *ui.Context, label, value, hint string, width float32, testLabel string) {
	t := c.Theme()
	ui.Column(c).Width(width).Padding(15, 16).Gap(5).Radius(8).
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
	metric(c, label, value, 150, testLabel)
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
