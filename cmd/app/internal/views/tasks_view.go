package views

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func tasksPage(c *ui.Context, page state.TaskPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "定时任务").FontSize(26).Bold()
			ui.Text(c, "配置、启用或修改定时任务，保存后立即生效").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if ui.PrimaryButton(c, "新建任务").Disabled(!page.Loaded || page.Loading || page.Busy || page.Dirty).Clicked() && actions.NewTask != nil {
			actions.NewTask()
		}
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy || page.Dirty).Clicked() && actions.ReloadTasks != nil {
			actions.ReloadTasks()
		}
	})

	moduleStatus(c, "定时任务操作失败", page.Err, page.FieldErrors, page.Notice)
	if page.Loading && !page.Loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "正在读取定时任务").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取定时任务").Bold()
			ui.Text(c, "点击重新读取后加载任务列表和可选的归属会话。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	ui.Split(c, moduleSplit(c, actions.TaskSplit, 520), func() {
		tasksListPanel(c, page, actions)
	}, func() {
		tasksInspector(c, page, actions)
	}).FillWidth().Grow(1).MinHeight(260).Disabled(page.Busy)
}

func tasksListPanel(c *ui.Context, page state.TaskPage, actions Actions) {
	t := c.Theme()
	ui.Column(c).FillHeight().Gap(10).Padding(0, 18, 0, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "任务列表").FontSize(14).Bold()
			ui.Spacer(c)
			ui.Textf(c, "%d 个", len(page.Tasks)).FontSize(12).TextColor(t.TextMuted)
		})

		selected := -1
		for i, task := range page.Tasks {
			if task.ID == page.Selected {
				selected = i
				break
			}
		}
		list := actions.TaskList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(page.Tasks) {
				return ""
			}
			return page.Tasks[row].Name
		}
		columns := []ui.TableColumn{
			{Title: "名称", MinWidth: 86},
			{Title: "状态", Width: 48, MinWidth: 44},
			{Title: "Cron", MinWidth: 96},
			{Title: "来源", MinWidth: 104},
			{Title: "下次执行", MinWidth: 110},
		}
		table := ui.Table(c, list, columns, len(page.Tasks), func(row, col int) {
			task := page.Tasks[row]
			switch col {
			case 0:
				ui.Text(c, task.Name).SingleLine()
			case 1:
				if task.Enabled {
					ui.Text(c, "启用").TextColor(t.Success)
				} else {
					ui.Text(c, "停用").TextColor(t.TextMuted)
				}
			case 2:
				ui.Text(c, task.Cron).SingleLine()
			case 3:
				source := taskSourceText(task)
				if task.SessionMissing {
					ui.Text(c, source).TextColor(t.Danger).SingleLine().Tooltip("任务保存的 session_id 在 sessions 表中不存在")
				} else {
					ui.Text(c, source).SingleLine()
				}
			case 4:
				if task.NextRun.IsZero() {
					ui.Text(c, "—").TextColor(t.TextMuted)
				} else {
					ui.Text(c, task.NextRun.Local().Format("01-02 15:04:05")).SingleLine()
				}
			}
		}).Grow(1).Label("定时任务列表").Disabled(page.Busy || page.Dirty)
		if table.Changed() && selected >= 0 && selected < len(page.Tasks) && actions.SelectTask != nil {
			actions.SelectTask(page.Tasks[selected].ID)
		}
	})
}

func tasksInspector(c *ui.Context, page state.TaskPage, actions Actions) {
	t := c.Theme()
	draft := page.Draft
	if !draft.New && draft.OriginalID == "" {
		ui.Column(c).FillHeight().Center().Gap(8).Padding(0, 0, 0, 18).Children(func() {
			ui.Text(c, "选择任务开始编辑").Bold()
			ui.Text(c, "也可以新建一个定时任务。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	update := func() {
		if actions.UpdateTaskDraft != nil {
			actions.UpdateTaskDraft(draft)
		}
	}
	var current *api.Task
	for i := range page.Tasks {
		if page.Tasks[i].ID == draft.OriginalID {
			current = &page.Tasks[i]
			break
		}
	}

	filter := page.SessionFilter
	sessionIDs := taskSessionIDs(filter.Results, draft.SessionID)
	draftSession, sessionMissing := taskDraftSession(page, current, draft.SessionID)
	ui.Scroll(c).FillHeight().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, 0, 18).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if draft.New {
					ui.Text(c, "新增定时任务").FontSize(18).Bold()
				} else {
					ui.Text(c, "编辑 "+draft.Name).FontSize(18).Bold()
				}
				ui.Spacer(c)
				if !draft.New {
					badge := draft.OriginalID
					if len(badge) > 8 {
						badge = badge[:8]
					}
					ui.Badge(c, badge)
				}
			})

			if current != nil {
				info := "下次执行："
				if current.NextRun.IsZero() {
					info += "未调度"
				} else {
					info += current.NextRun.Local().Format("2006-01-02 15:04:05")
				}
				if current.OneTime {
					info += "（单次任务，触发后自动删除）"
				}
				ui.Text(c, info).FontSize(12).TextColor(t.TextMuted)
			}

			ui.Form(c, func() {
				filterChannel := filter.Channel
				filterUser := filter.UserID
				updateFilter := func() {
					if actions.UpdateTaskSessionFilter != nil {
						actions.UpdateTaskSessionFilter(filterChannel, filterUser)
					}
				}
				ui.Field(c, "名称", func() {
					ui.TextInput(c, &draft.Name).Placeholder("例如 每日生产报表").OnChange(update)
				})
				ui.Field(c, "启用", func() {
					ui.Switch(c, &draft.Enabled).OnChange(update)
				})
				ui.Field(c, "单次执行", func() {
					ui.Switch(c, &draft.OneTime).OnChange(update)
				})
				ui.Field(c, "Cron 表达式", func() {
					ui.TextInput(c, &draft.Cron).Placeholder("0 0 9 * * *").OnChange(update)
					ui.Text(c, "6 位秒级格式：秒 分 时 天 月 周").FontSize(12).TextColor(t.TextMuted)
				})
				ui.Field(c, "来源", func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Select(c, &filterChannel, taskChannelOptions(page.Channels, filterChannel)).OnChange(updateFilter)
						if filterChannel != "" {
							if ui.Button(c, "清空").Clicked() {
								filterChannel = ""
								updateFilter()
							}
						}
					})
					if len(page.Channels) == 0 {
						ui.Text(c, "后端未返回渠道列表，当前使用默认渠道项").FontSize(12).TextColor(t.TextMuted)
					}
				})
				ui.Field(c, "用户", func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &filterUser).Placeholder("用户 ID").OnChange(updateFilter).Grow(1)
						if ui.Button(c, "查询会话").Disabled(filter.Searching).Clicked() {
							updateFilter()
							if actions.SearchTaskSessions != nil {
								actions.SearchTaskSessions()
							}
						}
					})
					switch {
					case filter.Searching:
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(12, 12)
							ui.Text(c, "正在筛选会话").FontSize(12).TextColor(t.TextMuted)
						})
					case filter.Err != "":
						ui.Text(c, filter.Err).FontSize(12).TextColor(t.Danger)
					case filter.Searched:
						ui.Textf(c, "匹配 %d 个会话", len(filter.Results)).FontSize(12).TextColor(t.TextMuted)
					default:
						ui.Text(c, "输入来源或用户后查询，避免一次加载全部会话").FontSize(12).TextColor(t.TextMuted)
					}
				})
				ui.Field(c, "会话 ID", func() {
					if len(sessionIDs) > 0 {
						ui.Combobox(c, &draft.SessionID, sessionIDs).OnChange(update)
					} else {
						ui.TextInput(c, &draft.SessionID).Placeholder("输入 session_id").OnChange(update)
					}
					hint := "tasks 表只保存 session_id，来源信息通过 sessions 表反查。"
					if sessionMissing {
						hint = "该 session_id 在 sessions 表中不存在，任务将无法执行，请重新选择。"
					} else if draftSession != nil {
						hint = sessionLabel(*draftSession)
					}
					ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(hint)
				})
				ui.Field(c, "来源信息", func() {
					switch {
					case sessionMissing:
						ui.Text(c, "会话缺失，无法确定渠道、账号、聊天和用户。").FontSize(12).TextColor(t.Danger)
					case draftSession == nil:
						ui.Text(c, "选择或输入有效会话后显示渠道、账号、聊天和用户。").FontSize(12).TextColor(t.TextMuted)
					default:
						ui.Textf(c, "渠道：%s · 账号：%s", valueOrDash(draftSession.Channel), valueOrDash(draftSession.AccountID)).FontSize(12)
						ui.Textf(c, "聊天：%s · 用户：%s", valueOrDash(draftSession.ChatID), valueOrDash(draftSession.UserID)).FontSize(12)
					}
				})
				ui.Field(c, "描述", func() {
					ui.TextInput(c, &draft.Description).Placeholder("可选，说明任务用途").OnChange(update)
				})
				ui.Field(c, "任务内容", func() {
					ui.TextArea(c, &draft.Content).Lines(5, 10).
						Placeholder("任务触发时发送给模型的指令").
						OnChange(update)
				})
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if !draft.New {
					remove := ui.Button(c, "删除任务").Disabled(page.Busy || page.Dirty)
					if remove.Clicked() && actions.DeleteTask != nil {
						actions.DeleteTask()
					}
				}
				ui.Spacer(c)
				if page.Dirty {
					if ui.Button(c, "放弃修改").Disabled(page.Busy).Clicked() && actions.DiscardTask != nil {
						actions.DiscardTask()
					}
				}
				if ui.PrimaryButton(c, "保存任务").Disabled(page.Busy).Clicked() && actions.SaveTask != nil {
					update()
					actions.SaveTask(draft)
				}
			})
		})
	})
}

func taskDraftSession(page state.TaskPage, current *api.Task, sessionID string) (*api.TaskSession, bool) {
	if current != nil && current.SessionID == sessionID {
		if current.Session != nil {
			return current.Session, false
		}
		if current.SessionMissing {
			return nil, true
		}
	}
	return findTaskSession(page.SessionFilter.Results, sessionID), false
}

func taskSourceText(task api.Task) string {
	if task.SessionMissing {
		return "会话缺失"
	}
	if task.Session != nil {
		parts := make([]string, 0, 2)
		if task.Session.Channel != "" {
			parts = append(parts, task.Session.Channel)
		}
		if task.Session.UserID != "" {
			parts = append(parts, task.Session.UserID)
		} else if task.Session.ChatID != "" {
			parts = append(parts, task.Session.ChatID)
		}
		if len(parts) > 0 {
			return strings.Join(parts, " / ")
		}
	}
	if task.SessionID != "" {
		return task.SessionID
	}
	return "—"
}

func valueOrDash(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

func taskChannelOptions(channels []string, selected string) []string {
	options := append([]string(nil), channels...)
	found := false
	for _, channel := range options {
		if channel == selected {
			found = true
			break
		}
	}
	if selected != "" && !found {
		options = append([]string{selected}, options...)
	}
	if len(options) == 0 {
		return []string{"wxcom", "telegram", "feishu", "whatsapp", "cli", "ws"}
	}
	return options
}

func taskSessionIDs(sessions []api.TaskSession, selected string) []string {
	ids := make([]string, 0, len(sessions)+1)
	seen := make(map[string]bool, len(sessions)+1)
	for _, session := range sessions {
		if session.SessionID == "" || seen[session.SessionID] {
			continue
		}
		seen[session.SessionID] = true
		ids = append(ids, session.SessionID)
	}
	if selected != "" && !seen[selected] {
		ids = append(ids, selected)
	}
	return ids
}

func findTaskSession(sessions []api.TaskSession, sessionID string) *api.TaskSession {
	for i := range sessions {
		if sessions[i].SessionID == sessionID {
			return &sessions[i]
		}
	}
	return nil
}

func sessionLabel(session api.TaskSession) string {
	created := ""
	if !session.CreateTime.IsZero() {
		created = " · " + session.CreateTime.Local().Format("2006-01-02 15:04")
	}
	return session.SessionID + " · " + session.Channel + " · " + session.ChatID + " · " + session.UserID + created
}
