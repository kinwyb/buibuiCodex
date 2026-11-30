package views

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func runtimePage(c *ui.Context, page state.RuntimePage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "运行参数").FontSize(26).Bold()
			ui.Text(c, "维护 WebSocket、Page Router、Delegation 和 MCP Server").TextColor(t.TextMuted)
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
	router := ws.PageRouter
	delegation := draft.Value.Delegation
	server := draft.Value.MCPServer

	ui.Column(c).FillWidth().Disabled(page.Busy).Children(func() {
		runtimeSection(c, "WebSocket", func() {
			ui.Form(c, func() {
				ui.Field(c, "启用", func() {
					ui.Switch(c, &ws.Enabled).OnChange(update)
				})
				ui.Field(c, "Host", func() {
					ui.TextInput(c, &ws.Host).OnChange(update)
				})
				ui.Field(c, "Port", func() {
					intNumber(c, &ws.Port, 1, 65535, 1, update)
				})
				ui.Field(c, "Path", func() {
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

		runtimeSection(c, "Page Router", func() {
			ui.Form(c, func() {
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

		runtimeSection(c, "Delegation", func() {
			ui.Form(c, func() {
				ui.Field(c, "启用", func() {
					ui.Switch(c, &delegation.Enabled).OnChange(update)
				})
				ui.Field(c, "Allowed Channels", func() {
					if len(page.ChannelOptions) == 0 {
						ui.Text(c, "当前没有已启用的可委派渠道。").FontSize(12).TextColor(t.TextMuted)
						return
					}
					ui.Column(c).Gap(4).Children(func() {
						for _, name := range page.ChannelOptions {
							selected := slices.Contains(delegation.AllowedChannels, name)
							option := name
							ui.Checkbox(c, &selected, option).OnChange(func() {
								delegation.AllowedChannels = toggleStrings(
									delegation.AllowedChannels,
									option,
									selected,
								)
								update()
							})
						}
					})
				})
			})
		})

		runtimeSection(c, "MCP Server", func() {
			ui.Form(c, func() {
				ui.Field(c, "名称", func() {
					ui.TextInput(c, &server.Name).OnChange(update)
				})
				ui.Field(c, "端口", func() {
					intNumber(c, &server.Port, 1, 65535, 1, update)
				})
				ui.Field(c, "Base URL", func() {
					ui.TextInput(c, &server.BaseURL).OnChange(update)
				})
				ui.Field(c, "Issuer", func() {
					ui.TextInput(c, &server.Issuer).OnChange(update)
				})
				ui.Field(c, "Audience", func() {
					ui.TextInput(c, &server.Audience).OnChange(update)
				})
				ui.Field(c, "Client Secret", func() {
					secretEditor(c, &server.ClientSecret,
						page.ConfiguredSecrets["mcp_server.clientSecret"], draft.ClearSecrets,
						"mcp_server.clientSecret", "输入新 Client Secret，留空表示不修改", update)
				})
			})
		})

		ui.Field(c, "发布备注", func() {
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

func runtimeSection(c *ui.Context, title string, body func()) {
	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Text(c, title).FontSize(14).Bold()
		body()
	})
	ui.Divider(c)
}
