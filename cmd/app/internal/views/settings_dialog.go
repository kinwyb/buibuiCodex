package views

import "github.com/egoist/mygo/ui"

// ConnectionSettings 是管理 REST 连接配置的编辑状态。
type ConnectionSettings struct {
	Open     *bool
	Profile  *string
	Profiles []string
	BaseURL  *string
	KeyFile  *string
	AuthKey  *string
	HasKey   *bool
	Error    *string
	Path     *string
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
			ui.Text(c, "配置管理 REST 服务端地址与认证密钥。").
				FontSize(12).TextColor(t.TextMuted)

			if len(settings.Profiles) > 0 && settings.Profile != nil {
				ui.Text(c, "连接环境").FontSize(12).Bold()
				profileSelect := ui.Select(c, settings.Profile, settings.Profiles).Label("连接环境")
				if profileSelect.Changed() && actions.SelectSettingsProfile != nil {
					actions.SelectSettingsProfile(*settings.Profile)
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
				ui.Text(c, "根密钥文件").FontSize(12).Bold()
				ui.TextInput(c, settings.KeyFile).
					Label("根密钥文件").
					Placeholder("~/.config/buibui/config.key")
			}
			if settings.AuthKey != nil {
				ui.Text(c, "认证密钥").FontSize(12).Bold()
				placeholder := "输入 Base64 认证密钥"
				if settings.HasKey != nil && *settings.HasKey {
					placeholder = "输入新密钥，留空表示不修改"
				} else if settings.KeyFile != nil && *settings.KeyFile != "" {
					placeholder = "留空使用根密钥文件自动派生"
				}
				ui.TextInput(c, settings.AuthKey).
					Label("认证密钥").
					Password().
					Placeholder(placeholder)
				if settings.HasKey != nil && *settings.HasKey {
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
				if ui.PrimaryButton(c, "保存连接").Clicked() && actions.SaveSettings != nil {
					actions.SaveSettings()
				}
			})
		})
	})
	if !open && actions.CloseSettings != nil {
		actions.CloseSettings()
	}
}
