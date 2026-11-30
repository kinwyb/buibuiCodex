package views

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

const (
	mappingTypeMCP         = "mcp"
	mappingTypeDigitalTwin = "digital_twin"
	mappingScopeMCPServer  = "mcp_server"
)

func mappingsPage(c *ui.Context, page state.MappingPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "用户映射").FontSize(26).Bold()
			ui.Text(c, "统一维护 MCP 与数字分身的外部用户映射").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if page.Dirty {
			if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardMapping != nil {
				actions.DiscardMapping()
			}
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadMappings != nil {
			actions.ReloadMappings()
		}
		if ui.PrimaryButton(c, "新增映射").Disabled(!page.Loaded || page.Loading || page.Busy || page.Dirty).Clicked() && actions.NewMapping != nil {
			actions.NewMapping()
		}
	})

	moduleStatus(c, "用户映射操作失败", page.Err, page.FieldErrors, page.Notice)
	if page.Loading && !page.Loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在读取用户映射").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取用户映射").Bold()
			ui.Text(c, "点击重新读取后加载当前 active revision。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	ui.Split(c, moduleSplit(c, actions.MappingSplit, 520), func() {
		mappingListPanel(c, page, actions)
	}, func() {
		mappingInspector(c, page, actions)
	}).FillWidth().Grow(1).MinHeight(260).Disabled(page.Busy)
}

func mappingListPanel(c *ui.Context, page state.MappingPage, actions Actions) {
	t := c.Theme()
	ui.Column(c).FillHeight().Gap(10).Padding(0, 18, 0, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "映射列表").FontSize(14).Bold()
			ui.Spacer(c)
			ui.Textf(c, "%d 条", len(page.Items)).FontSize(12).TextColor(t.TextMuted)
		})
		list := actions.MappingList
		if list == nil {
			list = &ui.ListState{}
		}
		selected := page.Selected
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(page.Items) {
				return ""
			}
			return mappingTypeLabel(page.Items[row].Type) + " " + page.Items[row].Source
		}
		columns := []ui.TableColumn{
			{Title: "类型", Width: 100, MinWidth: 88},
			{Title: "范围", Width: 130, MinWidth: 100},
			{Title: "来源用户", MinWidth: 120},
			{Title: "目标用户", MinWidth: 120},
		}
		table := ui.Table(c, list, columns, len(page.Items), func(row, col int) {
			item := page.Items[row]
			switch col {
			case 0:
				ui.Text(c, mappingTypeLabel(item.Type))
			case 1:
				if item.Type == mappingTypeMCP {
					ui.Text(c, "MCP Server")
				} else {
					ui.Text(c, item.Scope).SingleLine()
				}
			case 2:
				ui.Text(c, item.Source).SingleLine()
			case 3:
				ui.Text(c, item.Target).SingleLine()
			}
		}).Grow(1).Label("用户映射列表").Disabled(page.Busy || page.Dirty)
		if table.Changed() && selected >= 0 && selected < len(page.Items) && actions.SelectMapping != nil {
			actions.SelectMapping(selected)
		}
		if len(page.Items) == 0 {
			ui.Text(c, "新增映射后在这里统一维护。").FontSize(12).TextColor(t.TextMuted)
		}
	})
}

func mappingInspector(c *ui.Context, page state.MappingPage, actions Actions) {
	t := c.Theme()
	draft := page.Draft
	if !draft.New && (draft.OriginalIndex < 0 || draft.OriginalIndex >= len(page.Items)) {
		ui.Column(c).FillHeight().Center().Gap(8).Padding(0, 0, 0, 18).Children(func() {
			ui.Text(c, "选择映射开始编辑").Bold()
			ui.Text(c, "也可以新增一条映射。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	update := func() {
		if actions.UpdateMappingDraft != nil {
			actions.UpdateMappingDraft(draft)
		}
	}

	ui.Scroll(c).FillHeight().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, 0, 18).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if draft.New {
					ui.Text(c, "新增用户映射").FontSize(18).Bold()
				} else {
					ui.Text(c, "编辑用户映射").FontSize(18).Bold()
				}
				ui.Spacer(c)
				if page.CandidateRevision != 0 {
					ui.Badge(c, "候选 v"+strconv.FormatUint(page.CandidateRevision, 10))
				}
			})

			ui.Form(c, func() {
				ui.Field(c, "类型", func() {
					mappingType := 0
					if draft.Type == mappingTypeDigitalTwin {
						mappingType = 1
					}
					ui.Segmented(c, &mappingType, "MCP", "数字分身").OnChange(func() {
						if mappingType == 0 {
							draft.Type = mappingTypeMCP
							draft.Scope = mappingScopeMCPServer
						} else {
							draft.Type = mappingTypeDigitalTwin
							if draft.Scope == mappingScopeMCPServer {
								draft.Scope = ""
							}
							if draft.Scope == "" && len(page.AccountOptions) > 0 {
								draft.Scope = page.AccountOptions[0]
							}
						}
						update()
					})
				})
				ui.Field(c, "范围", func() {
					if draft.Type == mappingTypeMCP {
						ui.Text(c, "MCP Server").FontSize(13).TextColor(t.TextMuted)
						return
					}
					if len(page.AccountOptions) == 0 {
						ui.TextInput(c, &draft.Scope).Placeholder("企业微信账号 ID").OnChange(update)
						return
					}
					ui.Combobox(c, &draft.Scope, page.AccountOptions).OnChange(update)
				})
				ui.Field(c, "来源用户", func() {
					ui.TextInput(c, &draft.Source).Placeholder("外部系统用户 ID").OnChange(update)
				})
				ui.Field(c, "目标用户", func() {
					ui.TextInput(c, &draft.Target).Placeholder("映射后的 Web 用户 ID").OnChange(update)
				})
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
					if ui.Button(c, "删除映射").Disabled(page.Busy || page.Dirty).Clicked() && actions.DeleteMapping != nil {
						actions.DeleteMapping()
					}
				}
				ui.Spacer(c)
				activate := ui.Button(c, "激活候选").Disabled(page.Busy || page.CandidateRevision == 0 || page.Dirty)
				if activate.Clicked() && actions.ActivateMapping != nil {
					actions.ActivateMapping()
				}
				if ui.PrimaryButton(c, "保存候选").Disabled(page.Busy).Clicked() && actions.SaveMapping != nil {
					update()
					actions.SaveMapping(draft)
				}
			})
		})
	})
}

func mappingTypeLabel(kind string) string {
	if kind == mappingTypeDigitalTwin {
		return "数字分身"
	}
	return "MCP"
}
