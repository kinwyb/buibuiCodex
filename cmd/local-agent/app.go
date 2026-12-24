package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/credentials"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/logbook"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/runtime"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/views"
)

// loginClient 抽象登录请求，便于测试注入假实现。
type loginClient interface {
	Login(ctx context.Context, username, password string) (*api.LoginResult, error)
}

// agentRuntime 抽象本机执行运行时，便于测试注入假实现。
type agentRuntime interface {
	Connect(ctx context.Context) error
	Disconnect()
	State() runtime.State
}

type app struct {
	win           *mygo.Window
	creds         credentials.Store
	settingsStore settings.Store
	filesDir      string
	skillDir      string
	logs          *logbook.Book

	// 登录输入由界面直接绑定（UI 线程），提交时取快照。
	serverURL string
	username  string
	password  string

	mu       sync.Mutex
	busy     bool
	errText  string
	notice   string
	session  *views.Session
	token    string
	connStat runtime.State

	// Agent Profile 配置：只在 UI 线程访问（视图渲染 + 按钮回调）
	cfg      settings.Settings
	selected int
	draft    settings.Profile
	// 当前主界面页面（Agent 配置 / 数字分身），只在 UI 线程访问
	page views.Page

	rt       agentRuntime
	rtCancel context.CancelFunc

	// 测试可替换
	newClient  func(baseURL string) loginClient
	newRuntime func(runtime.Options) agentRuntime
	// pickFile 打开系统文件/目录选择器并在选中后回调；测试可替换。
	// 默认实现在独立 goroutine 里等待对话框，避免在视图回调中阻塞界面事件循环。
	pickFile func(title, defaultPath string, directory bool, onPick func(path string))
}

func newApp(creds credentials.Store, cfgStore settings.Store, filesDir, skillDir string, logs *logbook.Book) *app {
	a := &app{
		creds:         creds,
		settingsStore: cfgStore,
		filesDir:      filesDir,
		skillDir:      skillDir,
		logs:          logs,
		serverURL:     defaultServerURL,
		page:          views.PageAgent,
		newClient: func(baseURL string) loginClient {
			return api.New(baseURL, loginTimeout)
		},
		newRuntime: func(opts runtime.Options) agentRuntime {
			return runtime.New(opts)
		},
	}
	a.pickFile = func(title, defaultPath string, directory bool, onPick func(path string)) {
		go func() {
			log.Printf("打开文件选择: title=%q directory=%v defaultPath=%q", title, directory, defaultPath)
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:            a.win,
				Title:             title,
				DefaultPath:       defaultPath,
				Directory:         directory,
				CreateDirectories: directory,
			})
			a.win.Update(func() {
				if err != nil {
					log.Printf("文件选择失败: %v", err)
					a.setError(fmt.Errorf("选择失败: %w", err))
					return
				}
				if len(paths) == 0 {
					log.Printf("文件选择已取消: title=%q", title)
					return
				}
				log.Printf("文件选择结果: title=%q path=%q", title, paths[0])
				onPick(paths[0])
				a.clearNotice()
				a.invalidate()
			})
		}()
	}
	if cfgStore != nil {
		cfg, err := cfgStore.Load()
		if err != nil {
			log.Printf("load agent settings failed, use defaults: %v", err)
			cfg = settings.Defaults()
		}
		a.cfg = cfg.Normalize()
		a.selected = 0
		if len(a.cfg.Profiles) > 0 {
			a.draft = a.cfg.Profiles[0]
		}
	}
	// 记住上次登录的服务端与账号，仅作预填；仍要求输入密码重新登录。
	if creds != nil {
		if cred, err := creds.Load(); err == nil {
			if cred.BaseURL != "" {
				a.serverURL = cred.BaseURL
			}
			a.username = cred.UserID
		}
	}
	return a
}

func (a *app) view(c *ui.Context) {
	a.mu.Lock()
	sess, busy, errText, notice, conn := a.session, a.busy, a.errText, a.notice, a.connStat
	a.mu.Unlock()

	if sess == nil {
		views.RenderLoginPage(c, views.LoginPage{
			ServerURL: &a.serverURL,
			Username:  &a.username,
			Password:  &a.password,
			Busy:      busy,
			Error:     errText,
			Notice:    notice,
		}, views.LoginActions{Submit: a.submit})
		return
	}

	items := make([]views.AgentProfileItem, 0, len(a.cfg.Profiles))
	for _, p := range a.cfg.Profiles {
		items = append(items, views.AgentProfileItem{ID: p.ID, Name: p.Name})
	}
	var profile *settings.Profile
	if len(a.cfg.Profiles) > 0 && a.selected >= 0 && a.selected < len(a.cfg.Profiles) {
		profile = &a.draft
	}
	var logs []views.LogEntry
	if a.page == views.PageLog && a.logs != nil {
		for _, entry := range a.logs.Entries() {
			logs = append(logs, views.LogEntry{
				Time:  entry.Time.Format("15:04:05.000"),
				Level: entry.Level,
				Text:  entry.Text,
			})
		}
	}
	views.RenderMain(c, views.MainState{
		Session:        sess,
		Page:           a.page,
		Profiles:       items,
		Selected:       a.selected,
		Profile:        profile,
		Twin:           &a.cfg,
		ConnState:      conn,
		Logs:           logs,
		Error:          errText,
		Notice:         notice,
		EditingEnabled: !conn.Connecting && !conn.Connected,
	}, views.MainActions{
		SetPage:        a.setPage,
		Logout:         a.logout,
		SelectProfile:  a.selectProfile,
		AddProfile:     a.addProfile,
		DeleteProfile:  a.deleteProfile,
		SaveSettings:   func() { a.saveSettings() },
		BrowseCodex:    a.browseCodexBin,
		BrowseWorkDir:  a.browseWorkDir,
		BrowseSkillDir: a.browseSkillDir,
		BrowseBrowser:  a.browseBrowser,
		Connect:        a.connect,
		Disconnect:     a.disconnect,
		ClearLogs:      a.clearLogs,
	})
}

// ---- 登录 / 退出 ----

func (a *app) submit() {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return
	}
	serverURL := strings.TrimSpace(a.serverURL)
	username := strings.TrimSpace(a.username)
	password := a.password
	a.mu.Unlock()

	if serverURL == "" || username == "" || password == "" {
		a.setError(errors.New("请填写服务端地址、账号和密码"))
		return
	}
	baseURL, err := api.NormalizeBaseURL(serverURL)
	if err != nil {
		a.setError(err)
		return
	}

	a.mu.Lock()
	a.busy = true
	a.errText = ""
	a.notice = ""
	a.mu.Unlock()
	a.invalidate()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
		defer cancel()
		result, err := a.newClient(baseURL).Login(ctx, username, password)
		if err != nil {
			a.finishError(err)
			return
		}
		cred := credentials.Credential{
			BaseURL:   baseURL,
			UserID:    result.UserID,
			Token:     result.Token,
			ExpiresAt: result.ExpiresAt,
		}
		var saveErr error
		if a.creds == nil {
			saveErr = errors.New("未配置本地凭证存储")
		} else {
			saveErr = a.creds.Save(cred)
		}
		notice := ""
		if saveErr != nil {
			notice = "登录成功，但保存凭证失败：" + saveErr.Error()
		}
		a.finishLogin(&views.Session{
			UserID:    result.UserID,
			ServerURL: baseURL,
			ExpiresAt: result.ExpiresAt,
			Saved:     saveErr == nil,
		}, result.Token, notice)
	}()
}

func (a *app) finishLogin(session *views.Session, token, notice string) {
	if a.settingsStore != nil {
		cfg, err := a.settingsStore.Load()
		if err != nil {
			log.Printf("load agent settings failed, use defaults: %v", err)
			cfg = settings.Defaults()
		}
		a.cfg = cfg.Normalize()
	} else {
		a.cfg = settings.Defaults().Normalize()
	}
	a.selected = 0
	if len(a.cfg.Profiles) > 0 {
		a.draft = a.cfg.Profiles[0]
	}

	a.mu.Lock()
	a.busy = false
	a.errText = ""
	a.notice = notice
	a.session = session
	a.token = token
	a.password = ""
	a.mu.Unlock()
	a.invalidate()
}

func (a *app) logout() {
	a.disconnect()
	if a.creds != nil {
		if err := a.creds.Clear(); err != nil {
			log.Printf("clear credentials failed: %v", err)
		}
	}
	a.page = views.PageAgent
	a.mu.Lock()
	a.session = nil
	a.token = ""
	a.password = ""
	a.errText = ""
	a.notice = ""
	a.mu.Unlock()
	a.invalidate()
}

func (a *app) setPage(page views.Page) {
	if a.page == page {
		return
	}
	a.page = page
	a.clearNotice()
	a.invalidate()
}

func (a *app) clearLogs() {
	if a.logs == nil {
		return
	}
	a.logs.Clear()
	a.invalidate()
}

// ---- Agent Profile 配置 ----

func (a *app) applyDraft() {
	if a.selected >= 0 && a.selected < len(a.cfg.Profiles) {
		a.cfg.Profiles[a.selected] = a.draft
	}
}

func (a *app) selectProfile(index int) {
	if index < 0 || index >= len(a.cfg.Profiles) || index == a.selected {
		return
	}
	a.applyDraft()
	a.selected = index
	a.draft = a.cfg.Profiles[index]
	a.clearNotice()
	a.invalidate()
}

func (a *app) addProfile() {
	a.applyDraft()
	id := nextProfileID(a.cfg.Profiles)
	workDir := ""
	if len(a.cfg.Profiles) > 0 {
		workDir = a.cfg.Profiles[0].WorkDir
	}
	a.cfg.Profiles = append(a.cfg.Profiles, settings.Profile{
		ID:       id,
		Name:     "本机 Codex",
		Driver:   settings.DriverCodex,
		Enabled:  true,
		CodexBin: "codex",
		WorkDir:  workDir,
	})
	a.selected = len(a.cfg.Profiles) - 1
	a.draft = a.cfg.Profiles[a.selected]
	a.clearNotice()
	a.invalidate()
}

func (a *app) deleteProfile() {
	if len(a.cfg.Profiles) <= 1 {
		a.setError(errors.New("至少保留一个 Agent Profile"))
		return
	}
	a.applyDraft()
	a.cfg.Profiles = append(a.cfg.Profiles[:a.selected], a.cfg.Profiles[a.selected+1:]...)
	if a.selected >= len(a.cfg.Profiles) {
		a.selected = len(a.cfg.Profiles) - 1
	}
	a.draft = a.cfg.Profiles[a.selected]
	a.clearNotice()
	a.invalidate()
}

// browseCodexBin 打开系统文件选择器选择 codex 可执行文件。
func (a *app) browseCodexBin() {
	defaultPath := strings.TrimSpace(a.draft.CodexBin)
	if !filepath.IsAbs(defaultPath) {
		defaultPath = a.draft.WorkDir
	}
	a.pickFile("选择 Codex 可执行文件", defaultPath, false, func(path string) {
		a.draft.CodexBin = path
	})
}

// browseWorkDir 打开系统目录选择器选择 agent 工作目录。
func (a *app) browseWorkDir() {
	a.pickFile("选择 Agent 工作目录", a.draft.WorkDir, true, func(path string) {
		a.draft.WorkDir = path
	})
}

// browseSkillDir 打开系统目录选择器选择额外技能根目录。
func (a *app) browseSkillDir() {
	defaultPath := strings.TrimSpace(a.draft.SkillDir)
	if defaultPath == "" {
		defaultPath = a.draft.WorkDir
	}
	a.pickFile("选择额外技能目录", defaultPath, true, func(path string) {
		a.draft.SkillDir = path
	})
}

// browseBrowser 打开系统文件选择器选择数字分身 runner 使用的浏览器。
func (a *app) browseBrowser() {
	a.pickFile("选择浏览器可执行文件", a.cfg.BrowserPath, false, func(path string) {
		a.cfg.BrowserPath = path
	})
}

// validateTwinSettings 校验数字分身配置：启用时必须填写合法的前端地址。
func validateTwinSettings(cfg settings.Settings) error {
	if !cfg.RunnerEnabled {
		return nil
	}
	frontend := strings.TrimSpace(cfg.FrontendURL)
	if frontend == "" {
		return errors.New("启用数字分身需要填写数字分身前端地址")
	}
	parsed, err := url.Parse(frontend)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("数字分身前端地址需形如 http://localhost:5173")
	}
	return nil
}

func (a *app) saveSettings() bool {
	draft := a.draft
	draft.ID = strings.TrimSpace(draft.ID)
	if !validProfileID(draft.ID) {
		a.setError(errors.New("Profile ID 只能包含字母、数字、下划线和短横线"))
		return false
	}
	for i, p := range a.cfg.Profiles {
		if i != a.selected && p.ID == draft.ID {
			a.setError(fmt.Errorf("Profile ID [%s] 已存在", draft.ID))
			return false
		}
	}
	a.draft = draft
	a.applyDraft()
	a.cfg = a.cfg.Normalize()
	if err := validateTwinSettings(a.cfg); err != nil {
		a.setError(err)
		return false
	}
	// 定位规范化后的当前 profile（ID 可能相同，取第一个匹配）
	found := false
	for i, p := range a.cfg.Profiles {
		if p.ID == draft.ID {
			a.selected = i
			a.draft = p
			found = true
			break
		}
	}
	if !found {
		a.selected = 0
		if len(a.cfg.Profiles) > 0 {
			a.draft = a.cfg.Profiles[0]
		}
	}
	if a.settingsStore != nil {
		if err := a.settingsStore.Save(a.cfg); err != nil {
			a.setError(fmt.Errorf("保存配置失败: %w", err))
			return false
		}
	}
	a.setNotice("配置已保存")
	return true
}

// ---- 连接 / 断开 ----

func (a *app) connect() {
	a.mu.Lock()
	if a.rt != nil {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	if !a.saveSettings() {
		return
	}
	a.mu.Lock()
	sess := a.session
	token := a.token
	a.mu.Unlock()
	if sess == nil || token == "" {
		a.setError(errors.New("请先登录"))
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	rt := a.newRuntime(runtime.Options{
		BaseURL:  sess.ServerURL,
		Token:    token,
		UserID:   sess.UserID,
		Settings: a.cfg,
		FilesDir: a.filesDir,
		SkillDir: a.skillDir,
		OnState:  a.onRuntimeState,
	})

	a.mu.Lock()
	a.rt = rt
	a.rtCancel = cancel
	a.connStat = runtime.State{Connecting: true}
	a.errText = ""
	a.notice = ""
	a.mu.Unlock()
	a.invalidate()

	if err := rt.Connect(ctx); err != nil {
		cancel()
		a.mu.Lock()
		a.rt = nil
		a.rtCancel = nil
		a.connStat = runtime.State{Error: err.Error()}
		a.mu.Unlock()
		a.invalidate()
	}
}

func (a *app) disconnect() {
	a.mu.Lock()
	rt := a.rt
	cancel := a.rtCancel
	a.rt = nil
	a.rtCancel = nil
	a.connStat = runtime.State{}
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if rt != nil {
		rt.Disconnect()
	}
	a.invalidate()
}

func (a *app) onRuntimeState(state runtime.State) {
	a.mu.Lock()
	a.connStat = state
	a.mu.Unlock()
	a.invalidate()
}

// ---- 小工具 ----

func (a *app) setError(err error) {
	a.mu.Lock()
	a.busy = false
	a.errText = err.Error()
	a.notice = ""
	a.mu.Unlock()
	a.invalidate()
}

func (a *app) finishError(err error) {
	a.mu.Lock()
	a.busy = false
	a.errText = err.Error()
	a.mu.Unlock()
	a.invalidate()
}

func (a *app) setNotice(text string) {
	a.mu.Lock()
	a.errText = ""
	a.notice = text
	a.mu.Unlock()
	a.invalidate()
}

func (a *app) clearNotice() {
	a.mu.Lock()
	a.errText = ""
	a.notice = ""
	a.mu.Unlock()
}

func (a *app) invalidate() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

func nextProfileID(profiles []settings.Profile) string {
	used := make(map[string]struct{}, len(profiles))
	for _, p := range profiles {
		used[p.ID] = struct{}{}
	}
	for i := 2; ; i++ {
		id := fmt.Sprintf("profile-%d", i)
		if _, ok := used[id]; !ok {
			return id
		}
	}
}

func validProfileID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, ch := range id {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
}
