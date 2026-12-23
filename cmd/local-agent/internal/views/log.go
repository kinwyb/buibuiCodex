package views

import "github.com/egoist/mygo/ui"

// LogEntry 日志页展示的一条日志（时间已格式化）。
type LogEntry struct {
	Time  string
	Level string
	Text  string
}

// renderLogPage 渲染运行日志页：最新的日志在最上面，避免每次都要滚到底部。
func renderLogPage(c *ui.Context, s MainState, actions MainActions) {
	t := c.Theme()
	if len(s.Logs) == 0 {
		ui.Text(c, "暂无日志").FontSize(12).TextColor(t.TextMuted)
		return
	}
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		for i := len(s.Logs) - 1; i >= 0; i-- {
			entry := s.Logs[i]
			color := t.Text
			switch entry.Level {
			case "WARN":
				color = t.Warning
			case "ERROR":
				color = t.Danger
			case "DEBUG":
				color = t.TextMuted
			}
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, entry.Time).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, entry.Level).FontSize(11).TextColor(color).Width(46).Shrink(0)
				ui.Text(c, entry.Text).FontSize(12).TextColor(color).Grow(1).Selectable()
			})
		}
	})
}
