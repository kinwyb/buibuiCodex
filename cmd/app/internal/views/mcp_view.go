package views

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func mcpPage(c *ui.Context, page state.MCPPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "MCP 配置").FontSize(26).Bold()
			ui.Text(c, "管理 stdio 与 HTTP MCP，以及只写 Auth").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if page.Dirty {
			if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardMCP != nil {
				actions.DiscardMCP()
			}
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadMCP != nil {
			actions.ReloadMCP()
		}
		if ui.PrimaryButton(c, "新增 MCP").Disabled(!page.Loaded || page.Loading || page.Busy || page.Dirty).Clicked() && actions.NewMCP != nil {
			actions.NewMCP()
		}
	})

	if page.Err != "" {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
			ui.Icon(c, iconWarning).Size(18, 18).TextColor(t.Danger)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "MCP 配置操作失败").Bold()
				ui.Text(c, page.Err).FontSize(12).TextColor(t.TextMuted)
				for _, field := range page.FieldErrors {
					ui.Textf(c, "%s: %s", field.Path, field.Message).FontSize(12).TextColor(t.Danger)
				}
			})
		})
	}
	if page.Notice != "" {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 14).Radius(8).
			Background(t.Success.Alpha(0.1)).Border(1, t.Success.Alpha(0.25)).Children(func() {
			ui.Text(c, page.Notice).Bold().TextColor(t.Success)
		})
	}

	if page.Loading && !page.Loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在读取 MCP 配置").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取 MCP 配置").Bold()
			ui.Text(c, "点击重新读取后加载当前 active revision。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	ui.Split(c, moduleSplit(c, actions.MCPSplit, 520), func() {
		mcpListPanel(c, page, actions)
	}, func() {
		mcpInspector(c, page, actions)
	}).FillWidth().Grow(1).MinHeight(260).Disabled(page.Busy)
}

func mcpListPanel(c *ui.Context, page state.MCPPage, actions Actions) {
	t := c.Theme()
	ui.Column(c).FillHeight().Gap(10).Padding(0, 18, 0, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "MCP 列表").FontSize(14).Bold()
			ui.Spacer(c)
			ui.Textf(c, "%d 个", len(page.Items)).FontSize(12).TextColor(t.TextMuted)
		})
		selected := -1
		for i, item := range page.Items {
			if item.Config.Name == page.Selected {
				selected = i
				break
			}
		}
		list := actions.MCPList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(page.Items) {
				return ""
			}
			return page.Items[row].Config.Name
		}
		columns := []ui.TableColumn{
			{Title: "名称", Width: 105, MinWidth: 80},
			{Title: "模式", Width: 68, MinWidth: 58},
			{Title: "启用", Width: 58, MinWidth: 50},
			{Title: "命令或 URL", MinWidth: 140},
		}
		table := ui.Table(c, list, columns, len(page.Items), func(row, col int) {
			item := page.Items[row]
			switch col {
			case 0:
				ui.Text(c, item.Config.Name).SingleLine()
			case 1:
				if item.Config.URL != "" {
					ui.Text(c, "HTTP")
				} else {
					ui.Text(c, "stdio")
				}
			case 2:
				if item.Config.Enabled {
					ui.Text(c, "启用").TextColor(t.Success)
				} else {
					ui.Text(c, "禁用").TextColor(t.TextMuted)
				}
			case 3:
				endpoint := item.Config.Command
				if item.Config.URL != "" {
					endpoint = item.Config.URL
				}
				ui.Text(c, endpoint).SingleLine()
			}
		}).Grow(1).Label("MCP 列表").Disabled(page.Busy || page.Dirty)
		if table.Changed() && selected >= 0 && selected < len(page.Items) && actions.SelectMCP != nil {
			actions.SelectMCP(page.Items[selected].Config.Name)
		}
	})
}

func mcpInspector(c *ui.Context, page state.MCPPage, actions Actions) {
	t := c.Theme()
	draft := page.Draft
	if !draft.New && draft.OriginalName == "" {
		ui.Column(c).FillHeight().Center().Gap(8).Padding(0, 0, 0, 18).Children(func() {
			ui.Text(c, "选择 MCP 开始编辑").Bold()
			ui.Text(c, "也可以新增一个 MCP。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	update := func() {
		if actions.UpdateMCPDraft != nil {
			actions.UpdateMCPDraft(draft)
		}
	}

	ui.Scroll(c).FillHeight().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, 0, 18).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if draft.New {
					ui.Text(c, "新增 MCP").FontSize(18).Bold()
				} else {
					ui.Text(c, "编辑 "+draft.OriginalName).FontSize(18).Bold()
				}
				ui.Spacer(c)
				if page.CandidateRevision != 0 {
					ui.Badge(c, "候选 v"+strconv.FormatUint(page.CandidateRevision, 10))
				}
			})

			ui.Form(c, func() {
				ui.Field(c, "名称", func() {
					ui.TextInput(c, &draft.Name).ReadOnly(!draft.New).OnChange(update)
				})
				ui.Field(c, "启用", func() {
					ui.Switch(c, &draft.Enabled).OnChange(update)
				})
				ui.Field(c, "模式", func() {
					mode := 0
					if draft.Mode == "http" {
						mode = 1
					}
					ui.Segmented(c, &mode, "stdio", "HTTP").OnChange(func() {
						if mode == 0 {
							draft.Mode = "stdio"
							draft.URL = ""
							draft.Headers = nil
						} else {
							draft.Mode = "http"
							draft.Command = ""
							draft.Args = ""
							draft.Env = nil
						}
						update()
					})
				})
				if draft.Mode == "http" {
					ui.Field(c, "URL", func() {
						ui.TextInput(c, &draft.URL).OnChange(update)
					})
				} else {
					ui.Field(c, "命令", func() {
						ui.TextInput(c, &draft.Command).OnChange(update)
					})
					ui.Field(c, "参数", func() {
						ui.TextArea(c, &draft.Args).Lines(3, 5).Placeholder("每行一个参数").OnChange(update)
					})
				}
				ui.Field(c, "Auth", func() {
					status := "未配置"
					if draft.AuthConfigured {
						status = "已配置"
					}
					ui.Text(c, status).FontSize(12).TextColor(t.TextMuted)
					ui.TextInput(c, &draft.Auth).Password().Placeholder("输入新 Auth，留空表示不修改").OnChange(update)
					if draft.AuthConfigured {
						ui.Checkbox(c, &draft.ClearAuth, "清空已配置 Auth").
							Disabled(draft.Auth != "").
							OnChange(update)
					}
				})
				if draft.Mode == "http" {
					ui.Field(c, "Headers", func() {
						mcpKeyValueEditor(c, page, draft.Name, "http_headers", &draft.Headers, "添加 Header", update)
					})
				} else {
					ui.Field(c, "环境变量", func() {
						mcpKeyValueEditor(c, page, draft.Name, "env", &draft.Env, "添加环境变量", update)
					})
				}
				ui.Field(c, "发布备注", func() {
					ui.TextInput(c, &draft.Note).Placeholder("说明本次修改").OnChange(update)
				})
			})

			if page.CandidateRevision != 0 {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(10, 12).Radius(8).
					Background(t.Warning.Alpha(0.1)).Border(1, t.Warning.Alpha(0.25)).Children(func() {
					ui.Column(c).Gap(2).Children(func() {
						ui.Text(c, fmt.Sprintf("候选 v%d 已保存，尚未激活。", page.CandidateRevision)).Bold()
						ui.Text(c, "激活后 active 更新，running 保持不变直到服务重启。").FontSize(12).TextColor(t.TextMuted)
					})
				})
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if !draft.New {
					remove := ui.Button(c, "删除 MCP").Disabled(page.Busy || page.Dirty)
					if remove.Clicked() && actions.DeleteMCP != nil {
						actions.DeleteMCP()
					}
				}
				ui.Spacer(c)
				activate := ui.Button(c, "激活候选").Disabled(page.Busy || page.CandidateRevision == 0 || page.Dirty)
				if activate.Clicked() && actions.ActivateMCP != nil {
					actions.ActivateMCP()
				}
				if ui.PrimaryButton(c, "保存候选").Disabled(page.Busy).Clicked() && actions.SaveMCP != nil {
					update()
					actions.SaveMCP(draft)
				}
			})
		})
	})
}

func mcpKeyValueEditor(
	c *ui.Context,
	page state.MCPPage,
	serverName string,
	kind string,
	entries *[]state.KeyValueDraft,
	addLabel string,
	update func(),
) {
	t := c.Theme()
	values := append([]state.KeyValueDraft(nil), (*entries)...)
	ui.Column(c).Gap(6).Children(func() {
		for i := range values {
			index := i
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.TextInput(c, &values[index].Key).Placeholder("键").MinWidth(90).OnChange(func() {
					*entries = append([]state.KeyValueDraft(nil), values...)
					update()
				})
				ui.TextInput(c, &values[index].Value).Password().Placeholder("只写值").MinWidth(110).OnChange(func() {
					*entries = append([]state.KeyValueDraft(nil), values...)
					update()
				})
				path := state.SecretPath("mcp", serverName, kind, values[index].Key)
				if page.ConfiguredSecrets[path] {
					ui.Text(c, "已配置").FontSize(12).TextColor(t.Success).SingleLine().Width(46)
				}
				if ui.Button(c, "删除").Clicked() {
					*entries = append(append([]state.KeyValueDraft(nil), values[:index]...), values[index+1:]...)
					update()
				}
			})
		}
		if ui.Button(c, addLabel).Clicked() {
			*entries = append(append([]state.KeyValueDraft(nil), values...), state.KeyValueDraft{})
			update()
		}
	})
}
