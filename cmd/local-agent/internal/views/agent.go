package views

import (
	"github.com/egoist/mygo/ui"
)

// AgentProfileItem Profile 切换按钮的展示信息。
type AgentProfileItem struct {
	ID   string
	Name string
}

// renderAgentPage 渲染 Agent 配置页：Profile 切换与执行参数。
func renderAgentPage(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(16).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				ui.Text(c, "Agent Profile").FontSize(16).Bold()
				ui.Text(c, "连接服务端后，用户在线时优先由本机 agent 执行任务").
					FontSize(12).TextColor(t.TextMuted)
			})
			ui.Spacer(c)
			if ui.Button(c, "新增 Profile").Disabled(!s.EditingEnabled).Clicked() && actions.AddProfile != nil {
				actions.AddProfile()
			}
			if ui.Button(c, "删除当前").Disabled(!s.EditingEnabled).Clicked() && actions.DeleteProfile != nil {
				actions.DeleteProfile()
			}
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			for i, item := range s.Profiles {
				label := item.Name
				if label == "" {
					label = item.ID
				}
				if i == s.Selected {
					label = "● " + label
				}
				i := i
				if ui.Button(c, label).Clicked() && actions.SelectProfile != nil {
					actions.SelectProfile(i)
				}
			}
		})

		if s.Profile == nil {
			ui.Text(c, "没有可编辑的 Profile").FontSize(12).TextColor(t.TextMuted)
			return
		}
		ui.Column(c).FillWidth().Disabled(!s.EditingEnabled).Children(func() {
			ui.Form(c, func() {
				ui.Field(c, "Profile ID", func() {
					ui.TextInput(c, &s.Profile.ID).Placeholder("字母/数字/下划线/短横线")
				})
				ui.Field(c, "名称", func() {
					ui.TextInput(c, &s.Profile.Name)
				})
				ui.Field(c, "模型", func() {
					ui.TextInput(c, &s.Profile.Model).Placeholder("留空沿用本机 codex 配置")
				})
				ui.Field(c, "Codex 路径", func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &s.Profile.CodexBin).Grow(1).Placeholder("codex")
						if ui.Button(c, "选择文件").Clicked() && actions.BrowseCodex != nil {
							actions.BrowseCodex()
						}
					})
				})
				ui.Field(c, "工作目录", func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &s.Profile.WorkDir).Grow(1).Placeholder("默认用户 home 目录")
						if ui.Button(c, "选择目录").Clicked() && actions.BrowseWorkDir != nil {
							actions.BrowseWorkDir()
						}
					})
				})
				ui.Field(c, "额外技能目录", func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &s.Profile.SkillDir).Grow(1).Placeholder("可选，每个子目录包含 SKILL.md")
						if ui.Button(c, "选择技能目录").Clicked() && actions.BrowseSkillDir != nil {
							actions.BrowseSkillDir()
						}
					})
				})
				ui.Field(c, "说明（baseInstructions）", func() {
					ui.TextInput(c, &s.Profile.Description).Placeholder("可选")
				})
			})
		})
		if !s.EditingEnabled {
			ui.Text(c, "已连接时不可修改配置，请断开后编辑。").FontSize(12).TextColor(t.TextMuted)
		}
	})
}
