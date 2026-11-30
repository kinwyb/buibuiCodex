package views

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func providersPage(c *ui.Context, page state.ProviderPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "Provider 配置").FontSize(26).Bold()
			ui.Text(c, "维护模型供应商、默认模型和只写 API Key").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if page.Dirty {
			if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardProvider != nil {
				actions.DiscardProvider()
			}
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadProviders != nil {
			actions.ReloadProviders()
		}
		if ui.PrimaryButton(c, "新增 Provider").Disabled(!page.Loaded || page.Loading || page.Busy || page.Dirty).Clicked() && actions.NewProvider != nil {
			actions.NewProvider()
		}
	})

	if page.Err != "" {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
			ui.Icon(c, iconWarning).Size(18, 18).TextColor(t.Danger)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "Provider 配置操作失败").Bold()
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
			ui.Text(c, "正在读取 Provider 配置").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取 Provider 配置").Bold()
			ui.Text(c, "点击重新读取后加载当前 active revision。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	ui.Split(c, moduleSplit(c, actions.ProviderSplit, 520), func() {
		providerListPanel(c, page, actions)
	}, func() {
		providerInspector(c, page, actions)
	}).FillWidth().Grow(1).MinHeight(260).Disabled(page.Busy)
}

func providerListPanel(c *ui.Context, page state.ProviderPage, actions Actions) {
	t := c.Theme()
	ui.Column(c).FillHeight().Gap(10).Padding(0, 18, 0, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Provider 列表").FontSize(14).Bold()
			ui.Spacer(c)
			ui.Textf(c, "%d 个", len(page.Items)).FontSize(12).TextColor(t.TextMuted)
		})
		selected := -1
		for i, item := range page.Items {
			if item.Name == page.Selected {
				selected = i
				break
			}
		}
		list := actions.ProviderList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(page.Items) {
				return ""
			}
			return page.Items[row].Name
		}
		columns := []ui.TableColumn{
			{Title: "名称", Width: 90, MinWidth: 74},
			{Title: "默认", Width: 56, MinWidth: 50},
			{Title: "类型", Width: 72, MinWidth: 62},
			{Title: "API Base URL", MinWidth: 90},
			{Title: "默认模型", MinWidth: 92},
			{Title: "Secret", Width: 62, MinWidth: 56},
		}
		table := ui.Table(c, list, columns, len(page.Items), func(row, col int) {
			item := page.Items[row]
			switch col {
			case 0:
				ui.Text(c, item.Name).SingleLine()
			case 1:
				if page.DefaultProvider == item.Name {
					ui.Text(c, "默认").Bold().TextColor(t.Accent)
				} else {
					ui.Text(c, "—").TextColor(t.TextMuted)
				}
			case 2:
				ui.Text(c, item.Value.Provider).SingleLine()
			case 3:
				ui.Text(c, item.Value.APIBaseURL).SingleLine()
			case 4:
				ui.Text(c, item.Value.DefaultModel).SingleLine()
			case 5:
				if item.SecretConfigured {
					ui.Text(c, "已配置").TextColor(t.Success)
				} else {
					ui.Text(c, "未配置").TextColor(t.TextMuted)
				}
			}
		}).Grow(1).Label("Provider 列表").Disabled(page.Busy || page.Dirty)
		if table.Changed() && selected >= 0 && selected < len(page.Items) && actions.SelectProvider != nil {
			actions.SelectProvider(page.Items[selected].Name)
		}
	})
}

func providerInspector(c *ui.Context, page state.ProviderPage, actions Actions) {
	t := c.Theme()
	draft := page.Draft
	if !draft.New && draft.OriginalName == "" {
		ui.Column(c).FillHeight().Center().Gap(8).Padding(0, 0, 0, 18).Children(func() {
			ui.Text(c, "选择 Provider 开始编辑").Bold()
			ui.Text(c, "也可以新增一个 Provider。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	update := func() {
		if actions.UpdateProviderDraft != nil {
			actions.UpdateProviderDraft(draft)
		}
	}

	ui.Scroll(c).FillHeight().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, 0, 18).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if draft.New {
					ui.Text(c, "新增 Provider").FontSize(18).Bold()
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
				ui.Field(c, "类型", func() {
					ui.Combobox(c, &draft.Kind, []string{"openai", "anthropic"}).OnChange(update)
				})
				ui.Field(c, "API Base URL", func() {
					ui.TextInput(c, &draft.APIBaseURL).OnChange(update)
				})
				ui.Field(c, "默认模型", func() {
					ui.TextInput(c, &draft.DefaultModel).OnChange(update)
				})
				ui.Field(c, "API Key", func() {
					status := "未配置"
					if draft.APIKeyConfigured {
						status = "已配置"
					}
					ui.Text(c, status).FontSize(12).TextColor(t.TextMuted)
					ui.TextInput(c, &draft.APIKey).Password().Placeholder("输入新 Key，留空表示不修改").OnChange(update)
					if draft.APIKeyConfigured {
						ui.Checkbox(c, &draft.ClearAPIKey, "清空已配置 API Key").
							Disabled(draft.APIKey != "").
							OnChange(update)
					}
				})
				ui.Field(c, "默认 Provider", func() {
					ui.Checkbox(c, &draft.IsDefault, "设为默认").OnChange(update)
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
				if page.Busy {
					ui.Spinner(c).Size(16, 16)
					ui.Text(c, "正在提交").FontSize(12).TextColor(t.TextMuted)
				}
				ui.Spacer(c)
				activate := ui.Button(c, "激活候选").Disabled(page.Busy || page.CandidateRevision == 0 || page.Dirty)
				if activate.Clicked() && actions.ActivateProvider != nil {
					actions.ActivateProvider()
				}
				if ui.PrimaryButton(c, "保存候选").Disabled(page.Busy).Clicked() && actions.SaveProvider != nil {
					update()
					actions.SaveProvider(draft)
				}
			})
		})
	})
}
