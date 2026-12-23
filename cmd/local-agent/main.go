// Buibui 本机 Agent 桌面应用入口。
//
// 打开进入登录窗口；登录成功后进入主页面：连接服务端 /ws/agent，
// 以本机 Codex 作为执行 agent 处理普通对话（数字分身 runner 在后续版本接入）。
package main

import (
	"log"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/credentials"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
)

const (
	appTitle         = "Buibui 本机 Agent"
	defaultServerURL = "http://127.0.0.1:8765"
	loginTimeout     = 15 * time.Second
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

	a := newApp(
		credentials.NewFileStore(credPath),
		settings.NewFileStore(settingsPath),
		filepath.Join(dataDir, "tmp"),
	)
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     appTitle,
			Width:     720,
			Height:    760,
			MinWidth:  560,
			MinHeight: 560,
			StateKey:  "main",
			Content:   ui.View(a.view),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
