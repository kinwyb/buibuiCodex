package views

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// ConnectionSettings 是管理 REST 连接配置的编辑状态。
type ConnectionSettings struct {
	Open       *bool
	Profile    *string
	Profiles   []string
	NewProfile *string
	BaseURL    *string
	KeyFile    *string
	AuthKey    *string
	HasKey     *bool
	Error      *string
	Path       *string
}

func connectionDialog(c *ui.Context, settings ConnectionSettings, actions Actions) {
	if settings.Open == nil || !*settings.Open {
		return
	}
	t := c.Theme()
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(500).Gap(16).Children(func() {
			ui.Text(c, "连接设置").FontSize(22).Bold()
			ui.Text(c, "配置管理 REST 服务端地址、根密钥文件或认证密钥。").
				FontSize(12).TextColor(t.TextMuted)

			if len(settings.Profiles) > 0 && settings.Profile != nil {
				ui.Text(c, "连接环境").FontSize(12).Bold()
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					profileSelect := ui.Select(c, settings.Profile, settings.Profiles).
						Label("连接环境").Grow(1)
					if profileSelect.Changed() && actions.SelectSettingsProfile != nil {
						actions.SelectSettingsProfile(*settings.Profile)
					}
					if ui.Button(c, "删除环境").Disabled(len(settings.Profiles) <= 1).Clicked() &&
						actions.DeleteSettingsProfile != nil {
						actions.DeleteSettingsProfile()
					}
				})
				if settings.NewProfile != nil {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, settings.NewProfile).
							Label("新环境名称").
							Placeholder("新环境名称").
							Grow(1)
						if ui.Button(c, "新增环境").
							Disabled(strings.TrimSpace(*settings.NewProfile) == "").
							Clicked() && actions.AddSettingsProfile != nil {
							actions.AddSettingsProfile()
						}
					})
				}
			}
			if settings.BaseURL != nil {
				ui.Text(c, "REST 服务端地址").FontSize(12).Bold()
				ui.TextInput(c, settings.BaseURL).
					Label("REST 服务端地址").
					Placeholder("http://127.0.0.1:9091").
					AutoFocus()
			}
			if settings.KeyFile != nil {
				ui.Text(c, "服务端根密钥文件（可选）").FontSize(12).Bold()
				ui.TextInput(c, settings.KeyFile).
					Label("服务端根密钥文件").
					Placeholder("~/.config/buibui/config.key")
			}
			if settings.AuthKey != nil {
				ui.Text(c, "管理端认证密钥").FontSize(12).Bold()
				placeholder := "输入 Base64 认证密钥"
				if settings.KeyFile != nil && strings.TrimSpace(*settings.KeyFile) != "" {
					placeholder = "留空则由根密钥文件自动派生"
				} else if settings.HasKey != nil && *settings.HasKey {
					placeholder = "输入新密钥，留空表示不修改"
				}
				ui.TextInput(c, settings.AuthKey).
					Label("管理端认证密钥").
					Password().
					Placeholder(placeholder)
				if settings.KeyFile != nil && strings.TrimSpace(*settings.KeyFile) != "" {
					ui.Text(c, "认证密钥将由根密钥文件自动派生").
						FontSize(11).TextColor(t.TextMuted)
				} else if settings.HasKey != nil && *settings.HasKey {
					ui.Text(c, "已保存认证密钥").
						FontSize(11).TextColor(t.TextMuted)
				}
			}

			if settings.Error != nil && *settings.Error != "" {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(9, 11).Radius(7).
					Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
					ui.Icon(c, iconWarning).Size(15, 15).TextColor(t.Danger)
					ui.Text(c, *settings.Error).FontSize(12).TextColor(t.Danger)
				})
			}

			if settings.Path != nil && *settings.Path != "" {
				ui.Text(c, "配置文件").FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, *settings.Path).FontSize(11).TextColor(t.TextMuted).SingleLine()
			}

			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Spacer(c)
				if ui.Button(c, "取消").Clicked() && actions.CloseSettings != nil {
					actions.CloseSettings()
				}
				if ui.PrimaryButton(c, "保存修改").Clicked() && actions.SaveSettings != nil {
					actions.SaveSettings()
				}
			})
		})
	})
	if !open && actions.CloseSettings != nil {
		actions.CloseSettings()
	}
}
