// Buibui 本机 Agent 桌面应用入口。
//
// 打开进入登录窗口；登录成功后进入主页面：连接服务端 /ws/agent，
// 以本机 Codex 作为执行 agent 处理普通对话；启用数字分身时同时充当本机 runner，
// 在用户没有在线 Web 执行器时拉起本机页面执行数字分身任务。
package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/credentials"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/logbook"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/skill"
)

const (
	appTitle         = "Buibui 本机 Agent"
	defaultServerURL = "http://127.0.0.1:8765"
	loginTimeout     = 15 * time.Second
	appWidth         = 900
	appHeight        = 700
	appMinWidth      = 760
	appMinHeight     = 560
)

func main() {
	credPath, err := credentials.DefaultPath()
	if err != nil {
		log.Printf("解析凭证路径失败，退回当前目录: %v", err)
		credPath = "credentials.json"
	}
	settingsPath, err := settings.DefaultPath()
	if err != nil {
		log.Printf("解析配置路径失败，退回当前目录: %v", err)
		settingsPath = "settings.json"
	}
	dataDir := filepath.Dir(settingsPath)
	if dataDir == "" {
		dataDir = "."
	}
	// 日志同时写入内存缓冲（界面「日志」页查看）、终端和数据目录下的文件，便于排查。
	book := logbook.New(500)
	writers := []io.Writer{os.Stderr, book}
	// GUI（Finder/open）启动时没有终端可看 stderr，日志同时落一份到数据目录。
	if f, err := os.OpenFile(filepath.Join(dataDir, "local-agent.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		defer f.Close()
		writers = append(writers, f)
	}
	log.SetOutput(io.MultiWriter(writers...))

	skillDir, err := skill.Ensure(filepath.Join(dataDir, "skills"))
	if err != nil {
		log.Printf("写入内置技能失败，数字分身回复规范将不可用: %v", err)
		skillDir = ""
	}

	a := newApp(
		credentials.NewFileStore(credPath),
		settings.NewFileStore(settingsPath),
		filepath.Join(dataDir, "tmp"),
		skillDir,
		book,
	)
	book.SetOnAppend(a.invalidate)
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		a.disconnect()
	})
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     appTitle,
			Width:     appWidth,
			Height:    appHeight,
			MinWidth:  appMinWidth,
			MinHeight: appMinHeight,
			StateKey:  "main",
			Content:   ui.View(a.view),
		})
		// 旧版本保存的窗口偏小，布局改为侧栏 + 主页面后保证最小可用尺寸
		if w, h := a.win.Size(); w < appMinWidth || h < appMinHeight {
			a.win.SetSize(max(w, appMinWidth), max(h, appMinHeight))
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
