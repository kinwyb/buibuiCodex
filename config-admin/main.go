package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/api"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/state"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/views"
)

const adminClientFile = "admin-client.json"

type clientConfig struct {
	BaseURL      string `json:"base_url"`
	AdminAuthKey string `json:"admin_auth_key"`
}

type app struct {
	store *state.Store
	load  func(context.Context) (api.Overview, error)
	win   *mygo.Window
}

func newApp() *app {
	return &app{store: state.New()}
}

func (a *app) view(c *ui.Context) {
	views.Shell(c, a.store.Snapshot(), a.store.SetPage, a.reload)
}

func (a *app) reload() {
	if a.load == nil || !a.store.BeginLoad() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		overview, err := a.load(ctx)
		a.store.Finish(overview, err)
		if a.win != nil {
			a.win.Invalidate()
		}
	}()
}

func (a *app) loadFromUserData(ctx context.Context) (api.Overview, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return api.Overview{}, fmt.Errorf("定位 MyGo 用户数据目录: %w", err)
	}
	client, err := readClient(filepath.Join(dir, adminClientFile))
	if err != nil {
		return api.Overview{}, err
	}
	return client.LoadOverview(ctx)
}

func readClient(path string) (*api.Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", path, err)
	}
	var cfg clientConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.AdminAuthKey))
	if err != nil {
		return nil, fmt.Errorf("%s 的 admin_auth_key 不是有效 base64: %w", path, err)
	}
	client, err := api.New(cfg.BaseURL, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return client, nil
}

func main() {
	a := newApp()
	a.load = a.loadFromUserData
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     "Buibui Config Admin",
			Width:     1120,
			Height:    760,
			MinWidth:  760,
			MinHeight: 520,
			StateKey:  "config-admin",
			Content:   ui.View(a.view),
		})
		a.reload()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
