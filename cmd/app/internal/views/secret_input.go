package views

import "github.com/egoist/mygo/ui"

func secretEditor(
	c *ui.Context,
	value *string,
	configured bool,
	clear map[string]bool,
	path string,
	placeholder string,
	update func(),
) {
	t := c.Theme()
	status := "未配置"
	if configured {
		status = "已配置"
	}
	ui.Text(c, status).FontSize(12).TextColor(t.TextMuted)
	ui.TextInput(c, value).Password().Placeholder(placeholder).OnChange(func() {
		if *value != "" {
			delete(clear, path)
		}
		update()
	})
	if configured {
		checked := clear[path]
		ui.Checkbox(c, &checked, "清空已配置值").
			Disabled(*value != "").
			OnChange(func() {
				if checked {
					clear[path] = true
				} else {
					delete(clear, path)
				}
				update()
			})
	}
}

func intNumber(c *ui.Context, value *int, lo, hi, step float64, update func()) {
	number := float64(*value)
	ui.NumberInput(c, &number, lo, hi, step).OnChange(func() {
		*value = int(number)
		update()
	})
}
