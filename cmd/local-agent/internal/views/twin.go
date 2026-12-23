package views

import (
	"github.com/egoist/mygo/ui"
)

// renderTwinPage 渲染数字分身配置页：本机 runner 拉起页面执行器的参数。
func renderTwinPage(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	cfg := s.Twin
	if cfg == nil {
		return
	}
	ui.Column(c).FillWidth().Gap(14).Children(func() {
		ui.Text(c, "未启用时普通对话仍由本机 agent 执行；启用后没有 Web 页面执行器时由本机拉起页面。").
			FontSize(12).TextColor(t.TextMuted)
		ui.Column(c).FillWidth().Gap(12).Disabled(!s.EditingEnabled).Children(func() {
			ui.Checkbox(c, &cfg.RunnerEnabled, "启用数字分身（本机 runner 拉起页面执行器）")
			ui.Form(c, func() {
				ui.Field(c, "数字分身 Profile", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if ui.Button(c, twinProfileLabel(cfg.TwinProfile)).Clicked() {
							cfg.TwinProfile = ""
						}
						for _, item := range s.Profiles {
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
					ui.TextInput(c, &cfg.FrontendURL).
						Placeholder("bodaWay 页面地址，如 http://localhost:5173")
				})
				ui.Field(c, "浏览器路径", func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &cfg.BrowserPath).Grow(1).Placeholder("留空自动查找 Chrome/Chromium")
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
		if !s.EditingEnabled {
			ui.Text(c, "已连接时不可修改配置，请断开后编辑。").FontSize(12).TextColor(t.TextMuted)
		}
	})
}

func twinProfileLabel(selected string) string {
	label := "跟随默认 Profile"
	if selected == "" {
		return "● " + label
	}
	return label
}
