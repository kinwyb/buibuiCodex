package views

import (
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

var channelTabs = []string{"企业微信", "飞书", "Telegram", "WhatsApp", "CLI", "会话绑定"}

func channelsPage(c *ui.Context, page state.ChannelPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "Channel 配置").FontSize(26).Bold()
			ui.Text(c, "按接入类型维护渠道、企业微信多账号和会话绑定").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if page.Dirty {
			if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardChannels != nil {
				actions.DiscardChannels()
			}
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadChannels != nil {
			actions.ReloadChannels()
		}
		activate := ui.Button(c, "激活候选").Disabled(!page.Loaded || page.Busy || page.CandidateRevision == 0 || page.Dirty)
		if activate.Clicked() && actions.ActivateChannels != nil {
			actions.ActivateChannels()
		}
		if ui.PrimaryButton(c, "保存候选").Disabled(!page.Loaded || page.Busy || page.Loading).Clicked() && actions.SaveChannels != nil {
			actions.SaveChannels()
		}
	})

	moduleStatus(c, "Channel 配置操作失败", page.Err, page.FieldErrors, page.Notice)
	if page.Loading && !page.Loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在读取 Channel 配置").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取 Channel 配置").Bold()
			ui.Text(c, "点击重新读取后加载当前 active revision。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	draft := page.Draft
	if draft.ClearSecrets == nil {
		draft.ClearSecrets = make(map[string]bool)
	}
	saveDraft := func(value state.ChannelsDraft) {
		if actions.UpdateChannelsDraft != nil {
			actions.UpdateChannelsDraft(value)
		}
	}

	tab := page.Tab
	if tab < 0 || tab >= len(channelTabs) {
		tab = 0
	}
	if ui.Tabs(c, &tab, channelTabs...).Changed() && actions.SetChannelTab != nil {
		actions.SetChannelTab(tab)
	}

	ui.Column(c).FillWidth().Grow(1).Gap(14).Disabled(page.Busy).Children(func() {
		switch tab {
		case 1:
			feishuTab(c, page, draft, saveDraft)
		case 2:
			telegramTab(c, page, draft, saveDraft)
		case 3:
			whatsappTab(c, page, draft, saveDraft)
		case 4:
			cliTab(c, page, draft, saveDraft)
		case 5:
			bindingsTab(c, page, draft, actions, saveDraft)
		default:
			wxComTab(c, page, draft, actions, saveDraft)
		}
		ui.Field(c, "发布备注", func() {
			ui.TextInput(c, &draft.Note).Placeholder("说明本次修改").OnChange(func() {
				saveDraft(draft)
			})
		})
	})
}

func moduleStatus(
	c *ui.Context,
	title string,
	errText string,
	fields []api.ErrorField,
	notice string,
) {
	t := c.Theme()
	if errText != "" {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
			ui.Icon(c, iconWarning).Size(18, 18).TextColor(t.Danger)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, title).Bold()
				ui.Text(c, errText).FontSize(12).TextColor(t.TextMuted)
				for _, field := range fields {
					ui.Textf(c, "%s: %s", field.Path, field.Message).FontSize(12).TextColor(t.Danger)
				}
			})
		})
	}
	if notice != "" {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 14).Radius(8).
			Background(t.Success.Alpha(0.1)).Border(1, t.Success.Alpha(0.25)).Children(func() {
			ui.Text(c, notice).Bold().TextColor(t.Success)
		})
	}
}

func wxComTab(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	actions Actions,
	save func(state.ChannelsDraft),
) {
	update := func() {
		save(draft)
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "启用").FontSize(14).Bold()
		ui.Switch(c, &draft.Value.Channels.WxCom.Enabled).OnChange(update)
		ui.Spacer(c)
		if ui.Button(c, "新增账号").Disabled(page.Dirty || page.Busy).Clicked() && actions.NewWxComAccount != nil {
			actions.NewWxComAccount()
		}
	})

	ui.Split(c, moduleSplit(c, actions.ChannelSplit, 470), func() {
		wxComList(c, page, actions)
	}, func() {
		wxComInspector(c, page, draft, actions, save)
	}).FillWidth().Grow(1).MinHeight(260).Disabled(page.Busy)
}

func wxComList(c *ui.Context, page state.ChannelPage, actions Actions) {
	t := c.Theme()
	names := make([]string, 0, len(page.Draft.Value.Channels.WxCom.Accounts))
	for name := range page.Draft.Value.Channels.WxCom.Accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	ui.Column(c).FillHeight().Gap(10).Padding(0, 18, 0, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "账号列表").FontSize(14).TextColor(c.Theme().TextMuted)
			ui.Spacer(c)
			ui.Textf(c, "%d 个", len(names)).FontSize(12).TextColor(t.TextMuted)
		})
		selected := -1
		for i, name := range names {
			if name == page.SelectedAccount {
				selected = i
				break
			}
		}
		list := actions.WxComList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(names) {
				return ""
			}
			return names[row]
		}
		columns := []ui.TableColumn{
			{Title: "账号", Width: 90, MinWidth: 70},
			{Title: "启用", Width: 52, MinWidth: 46},
			{Title: "Bot ID", Width: 100, MinWidth: 76},
			{Title: "默认 Agent", Width: 95, MinWidth: 76},
			{Title: "分身", Width: 52, MinWidth: 46},
		}
		table := ui.Table(c, list, columns, len(names), func(row, col int) {
			account := page.Draft.Value.Channels.WxCom.Accounts[names[row]]
			switch col {
			case 0:
				ui.Text(c, names[row]).SingleLine()
			case 1:
				if account.Enabled {
					ui.Text(c, "启用").TextColor(t.Success)
				} else {
					ui.Text(c, "停用").TextColor(t.TextMuted)
				}
			case 2:
				ui.Text(c, account.BotID).SingleLine()
			case 3:
				ui.Text(c, account.DefaultAgent).SingleLine()
			case 4:
				if account.DigitalTwin != nil && account.DigitalTwin.Enabled {
					ui.Text(c, "开").TextColor(t.Accent)
				} else {
					ui.Text(c, "关").TextColor(t.TextMuted)
				}
			}
		}).Grow(1).Label("企业微信账号列表").Disabled(page.Busy || page.Dirty)
		if table.Changed() && selected >= 0 && selected < len(names) && actions.SelectWxComAccount != nil {
			actions.SelectWxComAccount(names[selected])
		}
		if len(names) == 0 {
			ui.Text(c, "新增账号后在这里编辑。").FontSize(12).TextColor(t.TextMuted)
		}
	})
}

func wxComInspector(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	actions Actions,
	save func(state.ChannelsDraft),
) {
	t := c.Theme()
	account := draft.Account
	if !account.New && account.OriginalID == "" {
		ui.Column(c).FillHeight().Center().Gap(8).Padding(0, 0, 0, 18).Children(func() {
			ui.Text(c, "选择企业微信账号开始编辑").Bold()
			ui.Text(c, "也可以新增一个账号。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	updateAccount := func() {
		draft.Account = account
		save(draft)
	}

	ui.Scroll(c).FillHeight().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, 0, 18).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if account.New {
					ui.Text(c, "新增企业微信账号").FontSize(18).Bold()
				} else {
					ui.Text(c, "编辑 "+account.OriginalID).FontSize(18).Bold()
				}
				ui.Spacer(c)
				if page.CandidateRevision != 0 {
					ui.Badge(c, "候选 v"+strconv.FormatUint(page.CandidateRevision, 10))
				}
			})

			ui.Form(c, func() {
				ui.Field(c, "账号 ID", func() {
					ui.TextInput(c, &account.ID).ReadOnly(!account.New).OnChange(updateAccount)
				})
				ui.Field(c, "启用", func() {
					ui.Switch(c, &account.Enabled).OnChange(updateAccount)
				})
				ui.Field(c, "Bot ID", func() {
					ui.TextInput(c, &account.BotID).OnChange(updateAccount)
				})
				ui.Field(c, "Secret", func() {
					path := state.SecretPath("channels", "wxcom", "accounts", account.ID, "secret")
					secretEditor(c, &account.Secret, account.SecretConfigured, draft.ClearSecrets, path,
						"输入新 Secret，留空表示不修改", updateAccount)
				})
				ui.Field(c, "授权账户", func() {
					ui.TextArea(c, &account.AllowedIDs).Lines(3, 5).Placeholder("每行一个 ID，留空表示不限制").OnChange(updateAccount)
				})
				ui.Field(c, "默认 Agent", func() {
					ui.Combobox(c, &account.DefaultAgent, page.AgentOptions).OnChange(updateAccount)
				})
				ui.Field(c, "数字分身", func() {
					ui.Switch(c, &account.DigitalTwin).OnChange(updateAccount)
				})
				if account.DigitalTwin {
					ui.Field(c, "分身模式", func() {
						mode := 0
						if account.Mode == api.DigitalTwinModeAction {
							mode = 1
						}
						ui.Segmented(c, &mode, "只读", "可操作").OnChange(func() {
							if mode == 1 {
								account.Mode = api.DigitalTwinModeAction
							} else {
								account.Mode = api.DigitalTwinModeRead
							}
							updateAccount()
						})
					})
					ui.Field(c, "离线降级", func() {
						fallback := 0
						if account.OfflineFallback == api.DigitalTwinOfflineFallbackFail {
							fallback = 1
						}
						ui.Segmented(c, &fallback, "转普通助手", "直接失败").OnChange(func() {
							if fallback == 1 {
								account.OfflineFallback = api.DigitalTwinOfflineFallbackFail
							} else {
								account.OfflineFallback = api.DigitalTwinOfflineFallbackAgent
							}
							updateAccount()
						})
					})
					ui.Field(c, "仅私聊", func() {
						ui.Checkbox(c, &account.PrivateChatOnly, "只允许私聊触发").OnChange(updateAccount)
					})
					ui.Field(c, "允许发送者", func() {
						ui.TextArea(c, &account.AllowedSenders).Lines(2, 4).
							Placeholder("每行一个发送者 ID").OnChange(updateAccount)
					})
					ui.Field(c, "固定映射用户", func() {
						ui.TextInput(c, &account.FixedUser).
							Placeholder("留空按发送者映射；填写 Web 用户 ID 后所有发送者都映射到该数字员工").
							OnChange(updateAccount)
					})
				}
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if !account.New {
					remove := ui.Button(c, "删除账号").Disabled(page.Busy || page.Dirty)
					if remove.Clicked() && actions.DeleteWxComAccount != nil {
						actions.DeleteWxComAccount(account.OriginalID)
					}
				}
				ui.Spacer(c)
				ui.Text(c, "修改后保存候选版本，再显式激活。").FontSize(12).TextColor(t.TextMuted)
			})
		})
	})
}

func feishuTab(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	save func(state.ChannelsDraft),
) {
	update := func() {
		save(draft)
	}
	channels := &draft.Value.Channels
	ui.Form(c, func() {
		ui.Field(c, "启用", func() {
			ui.Switch(c, &channels.Feishu.Enabled).OnChange(update)
		})
		ui.Field(c, "App ID", func() {
			ui.TextInput(c, &channels.Feishu.AppID).OnChange(update)
		})
		ui.Field(c, "App Secret", func() {
			secretEditor(c, &channels.Feishu.AppSecret,
				page.ConfiguredSecrets["channels.feishu.app_secret"], draft.ClearSecrets,
				"channels.feishu.app_secret", "输入新 App Secret，留空表示不修改", update)
		})
		ui.Field(c, "Encrypt Key", func() {
			secretEditor(c, &channels.Feishu.EncryptKey,
				page.ConfiguredSecrets["channels.feishu.encrypt_key"], draft.ClearSecrets,
				"channels.feishu.encrypt_key", "输入新 Encrypt Key，留空表示不修改", update)
		})
		ui.Field(c, "Verification Token", func() {
			secretEditor(c, &channels.Feishu.VerificationToken,
				page.ConfiguredSecrets["channels.feishu.verification_token"], draft.ClearSecrets,
				"channels.feishu.verification_token", "输入新 Token，留空表示不修改", update)
		})
		ui.Field(c, "Webhook 端口", func() {
			intNumber(c, &channels.Feishu.WebhookPort, 0, 65535, 1, update)
		})
		ui.Field(c, "授权账户", func() {
			ui.TextArea(c, &draft.FeishuAllowedIDs).Lines(2, 4).
				Placeholder("每行一个 ID，留空表示不限制").OnChange(func() {
				channels.Feishu.AllowedIDs = splitChannelList(draft.FeishuAllowedIDs)
				update()
			})
		})
	})
}

func telegramTab(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	save func(state.ChannelsDraft),
) {
	update := func() {
		save(draft)
	}
	channels := &draft.Value.Channels
	ui.Form(c, func() {
		ui.Field(c, "启用", func() {
			ui.Switch(c, &channels.Telegram.Enabled).OnChange(update)
		})
		ui.Field(c, "Token", func() {
			secretEditor(c, &channels.Telegram.Token,
				page.ConfiguredSecrets["channels.telegram.token"], draft.ClearSecrets,
				"channels.telegram.token", "输入新 Token，留空表示不修改", update)
		})
		ui.Field(c, "授权账户", func() {
			ui.TextArea(c, &draft.TelegramAllowedIDs).Lines(2, 4).
				Placeholder("每行一个 ID，留空表示不限制").OnChange(func() {
				channels.Telegram.AllowedIDs = splitChannelList(draft.TelegramAllowedIDs)
				update()
			})
		})
	})
}

func whatsappTab(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	save func(state.ChannelsDraft),
) {
	update := func() {
		save(draft)
	}
	channels := &draft.Value.Channels
	ui.Form(c, func() {
		ui.Field(c, "启用", func() {
			ui.Switch(c, &channels.WhatsApp.Enabled).OnChange(update)
		})
		ui.Field(c, "Bridge URL", func() {
			secretEditor(c, &channels.WhatsApp.BridgeURL,
				page.ConfiguredSecrets["channels.whatsapp.bridge_url"], draft.ClearSecrets,
				"channels.whatsapp.bridge_url", "输入新 Bridge URL，留空表示不修改", update)
		})
		ui.Field(c, "授权账户", func() {
			ui.TextArea(c, &draft.WhatsAppAllowedIDs).Lines(2, 4).
				Placeholder("每行一个 ID，留空表示不限制").OnChange(func() {
				channels.WhatsApp.AllowedIDs = splitChannelList(draft.WhatsAppAllowedIDs)
				update()
			})
		})
	})
}

func cliTab(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	save func(state.ChannelsDraft),
) {
	update := func() {
		save(draft)
	}
	channels := &draft.Value.Channels
	ui.Form(c, func() {
		ui.Field(c, "启用", func() {
			ui.Switch(c, &channels.CLI.Enabled).OnChange(update)
		})
		ui.Field(c, "默认 Agent", func() {
			ui.Combobox(c, &channels.CLI.DefaultAgent, page.AgentOptions).OnChange(update)
		})
		ui.Field(c, "授权账户", func() {
			ui.TextArea(c, &draft.CLIAllowedIDs).Lines(2, 4).
				Placeholder("每行一个 ID，留空表示不限制").OnChange(func() {
				channels.CLI.AllowedIDs = splitChannelList(draft.CLIAllowedIDs)
				update()
			})
		})
	})
}

func bindingsTab(
	c *ui.Context,
	page state.ChannelPage,
	draft state.ChannelsDraft,
	actions Actions,
	save func(state.ChannelsDraft),
) {
	update := func() {
		save(draft)
	}
	t := c.Theme()
	bindings := draft.Value.Channels.ThreadBindings
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "会话绑定").FontSize(14).Bold()
		ui.Spacer(c)
		if ui.PrimaryButton(c, "新增绑定").Clicked() && actions.NewBinding != nil {
			actions.NewBinding()
		}
		if ui.Button(c, "删除选中").Disabled(page.SelectedBinding < 0 || page.SelectedBinding >= len(bindings)).
			Clicked() && actions.DeleteBinding != nil {
			actions.DeleteBinding(page.SelectedBinding)
		}
	})

	selected := page.SelectedBinding
	if selected < 0 || selected >= len(bindings) {
		selected = -1
	}
	ui.Split(c, moduleSplit(c, actions.ChannelSplit, 470), func() {
		list := actions.BindingList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(bindings) {
				return ""
			}
			return bindings[row].SessionKey
		}
		columns := []ui.TableColumn{
			{Title: "Session Key", Width: 150, MinWidth: 100},
			{Title: "目标 Channel", Width: 105, MinWidth: 82},
			{Title: "目标 Agent", Width: 95, MinWidth: 76},
			{Title: "Priority", Width: 62, MinWidth: 54},
		}
		table := ui.Table(c, list, columns, len(bindings), func(row, col int) {
			binding := bindings[row]
			switch col {
			case 0:
				ui.Text(c, binding.SessionKey).SingleLine()
			case 1:
				ui.Text(c, binding.TargetChannel).SingleLine()
			case 2:
				ui.Text(c, binding.TargetAgent).SingleLine()
			case 3:
				ui.Textf(c, "%d", binding.Priority)
			}
		}).Grow(1).Label("会话绑定列表")
		if table.Changed() && selected >= 0 && actions.SelectBinding != nil {
			actions.SelectBinding(selected)
		}
		if len(bindings) == 0 {
			ui.Text(c, "暂无会话绑定。").FontSize(12).TextColor(t.TextMuted)
		}
	}, func() {
		if selected < 0 || selected >= len(bindings) {
			ui.Column(c).FillHeight().Center().Gap(8).Children(func() {
				ui.Text(c, "选择会话绑定开始编辑").Bold()
				ui.Text(c, "也可以新增一条绑定。").FontSize(12).TextColor(t.TextMuted)
			})
			return
		}
		binding := bindings[selected]
		updateBinding := func() {
			draft.Value.Channels.ThreadBindings[selected] = binding
			update()
		}
		ui.Form(c, func() {
			ui.Field(c, "Session Key", func() {
				ui.TextInput(c, &binding.SessionKey).Placeholder("channel:chatID").OnChange(updateBinding)
			})
			ui.Field(c, "目标 Channel", func() {
				ui.Combobox(c, &binding.TargetChannel, page.ChannelOptions).OnChange(updateBinding)
			})
			ui.Field(c, "目标 Agent", func() {
				ui.Combobox(c, &binding.TargetAgent, page.AgentOptions).OnChange(updateBinding)
			})
			ui.Field(c, "Priority", func() {
				intNumber(c, &binding.Priority, 0, 1000, 1, updateBinding)
			})
		})
	}).FillWidth().Grow(1).MinHeight(260)
}

func splitChannelList(value string) []string {
	var result []string
	for _, line := range strings.FieldsFunc(value, func(r rune) bool {
		return r == '\n' || r == ',' || r == '\r'
	}) {
		if line = strings.TrimSpace(line); line != "" {
			result = append(result, line)
		}
	}
	return result
}
