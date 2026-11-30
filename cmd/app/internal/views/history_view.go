package views

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func historyPage(c *ui.Context, page state.HistoryPage, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "发布历史").FontSize(26).Bold()
			ui.Text(c, "查看不可变版本摘要并回滚 active revision").TextColor(t.TextMuted)
		})
		ui.Spacer(c)
		if ui.Button(c, "重新读取").Disabled(page.Loading || page.Busy).Clicked() &&
			actions.ReloadHistory != nil {
			actions.ReloadHistory()
		}
	})

	if page.Err != "" {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
			Background(t.Danger.Alpha(0.1)).Border(1, t.Danger.Alpha(0.3)).Children(func() {
			ui.Icon(c, iconWarning).Size(18, 18).TextColor(t.Danger)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "发布历史操作失败").Bold()
				ui.Text(c, page.Err).FontSize(12).TextColor(t.TextMuted)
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
			ui.Text(c, "正在读取发布历史").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if !page.Loaded {
		ui.Column(c).Padding(20).Gap(6).Children(func() {
			ui.Text(c, "尚未读取发布历史").Bold()
			ui.Text(c, "点击重新读取后加载版本列表。").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
		historyMetric(c, "active revision", page.ActiveRevision, "history-active")
		historyMetric(c, "running revision", page.RunningRevision, "history-running")
		status := "已同步"
		hint := "running revision 与 active revision 一致"
		if page.PendingRestart || page.ActiveRevision != page.RunningRevision {
			status = "待重启"
			hint = "回滚已生效，业务服务重启后加载"
		}
		ui.Column(c).Grow(1).Padding(15, 16).Gap(5).Radius(8).
			Background(t.Surface).Border(1, t.Border).Children(func() {
			ui.Text(c, "运行状态").FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, status).FontSize(20).Bold().
				TextColor(historyStatusColor(t, status))
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted)
		}).Label("运行状态: " + status + " history-status")
	})

	ui.Column(c).FillWidth().Grow(1).Gap(10).Children(func() {
		ui.Text(c, "版本列表").FontSize(14).Bold()
		selected := -1
		for i, item := range page.Items {
			if item.Revision == page.Selected {
				selected = i
				break
			}
		}
		list := actions.HistoryList
		if list == nil {
			list = &ui.ListState{}
		}
		list.Selected = &selected
		list.Label = func(row int) string {
			if row < 0 || row >= len(page.Items) {
				return ""
			}
			return "版本 v" + strconv.FormatUint(page.Items[row].Revision, 10)
		}
		columns := []ui.TableColumn{
			{Title: "版本", Width: 100, MinWidth: 80},
			{Title: "创建时间", Width: 185, MinWidth: 160},
			{Title: "备注", Width: 300, MinWidth: 180},
			{Title: "active", Width: 85, MinWidth: 72},
			{Title: "running", Width: 85, MinWidth: 72},
		}
		table := ui.Table(c, list, columns, len(page.Items), func(row, col int) {
			item := page.Items[row]
			switch col {
			case 0:
				ui.Text(c, "v"+strconv.FormatUint(item.Revision, 10)).Bold()
			case 1:
				ui.Text(c, item.CreatedAt.Local().Format("2006-01-02 15:04:05")).SingleLine()
			case 2:
				note := item.Note
				if note == "" {
					note = "—"
				}
				ui.Text(c, note).SingleLine()
			case 3:
				if item.Active {
					ui.Text(c, "active").Bold().TextColor(t.Accent)
				} else {
					ui.Text(c, "—").TextColor(t.TextMuted)
				}
			case 4:
				if item.Running {
					ui.Text(c, "running").Bold().TextColor(t.Success)
				} else {
					ui.Text(c, "—").TextColor(t.TextMuted)
				}
			}
		}).Grow(1).Label("发布历史列表").Disabled(page.Busy)
		if table.Changed() && selected >= 0 && selected < len(page.Items) &&
			actions.SelectHistory != nil {
			actions.SelectHistory(page.Items[selected].Revision)
		}
	})

	selected := findHistoryItem(page.Items, page.Selected)
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Padding(12, 14).Radius(8).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Column(c).Grow(1).Gap(3).Children(func() {
			if selected == nil {
				ui.Text(c, "选择一个版本").Bold()
				ui.Text(c, "激活旧版本会切换 active revision，running revision 保持不变。").
					FontSize(12).TextColor(t.TextMuted)
			} else {
				ui.Text(c, "已选择 v"+strconv.FormatUint(selected.Revision, 10)).Bold()
				ui.Text(c, selected.Note).FontSize(12).TextColor(t.TextMuted).SingleLine()
			}
		})
		buttonLabel := "激活所选版本"
		if selected != nil {
			buttonLabel = "激活 v" + strconv.FormatUint(selected.Revision, 10)
		}
		disabled := page.Busy || selected == nil || selected.Active || selected.Revision == 0
		if ui.PrimaryButton(c, buttonLabel).Disabled(disabled).Clicked() &&
			actions.RequestHistory != nil && selected != nil {
			actions.RequestHistory(selected.Revision)
		}
	})

	if page.ConfirmRevision != 0 {
		open := true
		result := ui.AlertDialog(
			c,
			&open,
			"确认回滚配置？",
			fmt.Sprintf(
				"将 active revision 从 v%d 切换到 v%d。running revision v%d 保持不变，业务服务重启后生效。",
				page.ActiveRevision,
				page.ConfirmRevision,
				page.RunningRevision,
			),
			"取消",
			"确认激活",
		)
		switch {
		case result == 1 && actions.ActivateHistory != nil:
			actions.ActivateHistory()
		case !open && actions.CancelHistory != nil:
			actions.CancelHistory()
		}
	}
}

func historyMetric(c *ui.Context, label string, revision uint64, testLabel string) {
	t := c.Theme()
	value := "v" + strconv.FormatUint(revision, 10)
	ui.Column(c).Grow(1).Padding(15, 16).Gap(5).Radius(8).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, value).FontSize(24).Bold().SingleLine()
	}).Label(label + ": " + value + " " + testLabel)
}

func historyStatusColor(t *ui.Theme, status string) ui.Color {
	if status == "待重启" {
		return t.Warning
	}
	return t.Success
}

func findHistoryItem(items []api.RevisionSummary, revision uint64) *api.RevisionSummary {
	for i := range items {
		if items[i].Revision == revision {
			return &items[i]
		}
	}
	return nil
}
