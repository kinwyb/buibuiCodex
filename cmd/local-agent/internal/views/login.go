// Package views 本机 app 的界面视图。
package views

import (
	"github.com/egoist/mygo/ui"
)

// Session 已登录状态（用于展示）。
type Session struct {
	UserID    string
	ServerURL string
	ExpiresAt int64
	Saved     bool
}

// LoginPage 登录页渲染状态。输入字段用指针绑定，内容保留在 app 状态里。
type LoginPage struct {
	ServerURL *string
	Username  *string
	Password  *string
	Busy      bool
	Error     string
	Notice    string
}

// LoginActions 登录页动作回调。
type LoginActions struct {
	Submit func()
}

// RenderLoginPage 渲染账号密码登录页。
func RenderLoginPage(c *ui.Context, page LoginPage, actions LoginActions) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(28).Gap(14).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "Buibui 本机 Agent").FontSize(24).Bold()
			ui.Text(c, "登录后连接服务端，由本机执行 agent 处理任务").
				FontSize(12).TextColor(t.TextMuted)
		})

		renderLoginForm(c, page, actions)
	})
}

func renderLoginForm(c *ui.Context, page LoginPage, actions LoginActions) {
	t := c.Theme()
	ui.Form(c, func() {
		ui.Field(c, "服务端地址", func() {
			ui.TextInput(c, page.ServerURL).
				Placeholder("http://127.0.0.1:8765").
				MinWidth(320)
		})
		ui.Field(c, "账号", func() {
			ui.TextInput(c, page.Username).
				Placeholder("工号 / 用户名").
				MinWidth(320)
		})
		ui.Field(c, "密码", func() {
			ui.TextInput(c, page.Password).
				Password().
				Placeholder("密码").
				MinWidth(320)
		})
	})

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

	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		if page.Busy {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在登录…").FontSize(12).TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		if ui.PrimaryButton(c, "登录").Disabled(page.Busy).Clicked() && actions.Submit != nil {
			actions.Submit()
		}
	})
}
