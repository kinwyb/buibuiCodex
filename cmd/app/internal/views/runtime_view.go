package views

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func runtimePage(c *ui.Context, page state.RuntimePage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "运行参数").FontSize(26).Bold()
			ui.Text(c, "维护 WebSocket、页面路由、数字分身、数字分身 Runner、Docker 和 MCP Server").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if page.Dirty {
			if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardRuntime != nil {
				actions.DiscardRuntime()
			}
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadRuntime != nil {
			actions.ReloadRuntime()
		}
		activate := ui.Button(c, "激活候选").Disabled(!page.Loaded || page.Busy || page.CandidateRevision == 0 || page.Dirty)
		if activate.Clicked() && actions.ActivateRuntime != nil {
			actions.ActivateRuntime()
		}
		if ui.PrimaryButton(c, "保存候选").Disabled(!page.Loaded || page.Busy || page.Loading).Clicked() && actions.SaveRuntime != nil {
			actions.SaveRuntime()
		}
	})

	moduleStatus(c, "运行参数操作失败", page.Err, page.FieldErrors, page.Notice)
	if page.Loading && !page.Loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在读取运行参数").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取运行参数").Bold()
			ui.Text(c, "点击重新读取后加载当前 active revision。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	draft := page.Draft
	if draft.ClearSecrets == nil {
		draft.ClearSecrets = make(map[string]bool)
	}
	update := func() {
		if actions.UpdateRuntimeDraft != nil {
			actions.UpdateRuntimeDraft(draft)
		}
	}
	if draft.Value.WebSocket == nil {
		draft.Value.WebSocket = &api.WebSocket{}
	}
	ws := draft.Value.WebSocket
	if ws.PageRouter == nil {
		ws.PageRouter = &api.PageRouter{}
	}
	if draft.Value.Delegation == nil {
		draft.Value.Delegation = &api.Delegation{}
	}
	if draft.Value.MCPServer == nil {
		draft.Value.MCPServer = &api.MCPServerConfig{}
	}
	if draft.Value.TwinRunner == nil {
		draft.Value.TwinRunner = &api.TwinRunner{}
	}
	router := ws.PageRouter
	delegation := draft.Value.Delegation
	server := draft.Value.MCPServer
	twinRunner := draft.Value.TwinRunner

	ui.Column(c).FillWidth().Disabled(page.Busy).Children(func() {
		runtimeSection(c, "基础配置", func() ui.Element {
			return ui.Form(c, func() {
				ui.Field(c, "Docker 镜像", func() {
					ui.TextInput(c, &draft.Value.DockerImage).
						Placeholder("留空使用 Agent 默认镜像").
						OnChange(update)
				})
				ui.Field(c, "数字分身", func() {
					ui.Switch(c, &delegation.Enabled).OnChange(update)
				})
			})
		})

		runtimeSection(c, "WebSocket", func() ui.Element {
			return ui.Form(c, func() {
				ui.Field(c, "启用", func() {
					ui.Switch(c, &ws.Enabled).OnChange(update)
				})
				ui.Field(c, "监听地址", func() {
					ui.TextInput(c, &ws.Host).OnChange(update)
				})
				ui.Field(c, "端口号", func() {
					intNumber(c, &ws.Port, 1, 65535, 1, update)
				})
				ui.Field(c, "路径", func() {
					ui.TextInput(c, &ws.Path).OnChange(update)
				})
				ui.Field(c, "读超时（秒）", func() {
					intNumber(c, &ws.ReadTimeout, 1, 3600, 1, update)
				})
				ui.Field(c, "写超时（秒）", func() {
					intNumber(c, &ws.WriteTimeout, 1, 3600, 1, update)
				})
				ui.Field(c, "最大连接数", func() {
					intNumber(c, &ws.MaxClients, 1, 100000, 1, update)
				})
				ui.Field(c, "单文件上限（MB）", func() {
					size := int(ws.MaxUploadSize >> 20)
					intNumber(c, &size, 1, 10240, 1, func() {
						ws.MaxUploadSize = int64(size) << 20
						update()
					})
				})
				ui.Field(c, "文件保留（小时）", func() {
					ttl := ws.FileTTL / 3600
					intNumber(c, &ttl, 1, 8760, 1, func() {
						ws.FileTTL = ttl * 3600
						update()
					})
				})
			})
		})

		runtimeSection(c, "MCP Server", func() ui.Element {
			return ui.Form(c, func() {
				ui.Field(c, "名称", func() {
					ui.TextInput(c, &server.Name).OnChange(update)
				})
				ui.Field(c, "端口", func() {
					intNumber(c, &server.Port, 1, 65535, 1, update)
				})
				ui.Field(c, "API地址", func() {
					ui.TextInput(c, &server.BaseURL).OnChange(update)
				})
				ui.Field(c, "SSO地址", func() {
					ui.TextInput(c, &server.Audience).OnChange(update)
				})
				ui.Field(c, "SSO回调地址", func() {
					ui.TextInput(c, &server.Issuer).OnChange(update)
				})
				ui.Field(c, "客户端 ID", func() {
					ui.TextInput(c, &server.ClientID).OnChange(update)
				})
				ui.Field(c, "SSO客户端密钥", func() {
					secretEditor(c, &server.ClientSecret,
						page.ConfiguredSecrets["mcp_server.clientSecret"], draft.ClearSecrets,
						"mcp_server.clientSecret", "输入新 Client Secret，留空表示不修改", update)
				})
			})
		})

		runtimeSection(c, "页面路由", func() ui.Element {
			return ui.Form(c, func() {
				ui.Field(c, "启用", func() {
					ui.Switch(c, &router.Enabled).OnChange(update)
				})
				ui.Field(c, "模型", func() {
					ui.TextInput(c, &router.Model).OnChange(update)
				})
				ui.Field(c, "超时（秒）", func() {
					intNumber(c, &router.Timeout, 1, 600, 1, update)
				})
				ui.Field(c, "最大动作数", func() {
					intNumber(c, &router.MaxActions, 1, 1000, 1, update)
				})
				ui.Field(c, "API Key", func() {
					secretEditor(c, &router.APIKey,
						page.ConfiguredSecrets["websocket.page_router.api_key"], draft.ClearSecrets,
						"websocket.page_router.api_key", "输入新 API Key，留空表示不修改", update)
				})
			})
		})

		runtimeSection(c, "数字分身 Runner", func() ui.Element {
			return ui.Form(c, func() {
				ui.Field(c, "服务端兜底", func() {
					ui.Switch(c, &twinRunner.Enabled).OnChange(update)
				})
				ui.Field(c, "服务端 Base URL", func() {
					ui.TextInput(c, &twinRunner.BaseURL).
						Placeholder("http://127.0.0.1:8770").
						OnChange(update)
				})
				ui.Field(c, "服务端 Secret", func() {
					secretEditor(c, &twinRunner.Secret,
						page.ConfiguredSecrets["twin_runner.secret"], draft.ClearSecrets,
						"twin_runner.secret", "输入 Runner Secret，留空表示不修改", update)
				})
				ui.Field(c, "Ready 超时（秒）", func() {
					intNumber(c, &twinRunner.ReadyTimeoutSeconds, 1, 3600, 1, update)
				})
				ui.Field(c, "控制超时（秒）", func() {
					intNumber(c, &twinRunner.RequestTimeoutSeconds, 1, 3600, 1, update)
				})
				ui.Field(c, "空闲关闭（秒）", func() {
					intNumber(c, &twinRunner.IdleCloseSeconds, 1, 86400, 10, update)
				})
			})
		})

		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Text(c, "发布备注").FontSize(14).Bold()
			ui.TextInput(c, &draft.Note).Placeholder("说明本次修改").OnChange(update)
		})

		if page.CandidateRevision != 0 {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(10, 12).Radius(8).
				Background(t.Warning.Alpha(0.1)).Border(1, t.Warning.Alpha(0.25)).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, "候选 v"+strconv.FormatUint(page.CandidateRevision, 10)+" 已保存，尚未激活。").Bold()
					ui.Text(c, "激活后 active 更新，running 保持不变直到服务重启。").FontSize(12).TextColor(t.TextMuted)
				})
			})
		}
	})
}

func runtimeSection(c *ui.Context, title string, body func() ui.Element) {
	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Text(c, title).FontSize(14).Bold()
		body().PaddingX(20)
	})
	ui.Divider(c).MarginY(10)
}
