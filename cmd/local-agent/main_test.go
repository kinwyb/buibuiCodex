package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/credentials"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/logbook"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/runtime"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/views"
)

type fakeCredStore struct {
	mu    sync.Mutex
	cred  credentials.Credential
	found bool
}

func (s *fakeCredStore) Load() (credentials.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.found {
		return credentials.Credential{}, credentials.ErrNotFound
	}
	return s.cred, nil
}

func (s *fakeCredStore) Save(cred credentials.Credential) error {
	s.mu.Lock()
	s.cred = cred
	s.found = true
	s.mu.Unlock()
	return nil
}

func (s *fakeCredStore) Clear() error {
	s.mu.Lock()
	s.cred = credentials.Credential{}
	s.found = false
	s.mu.Unlock()
	return nil
}

func (s *fakeCredStore) saved() (credentials.Credential, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cred, s.found
}

type fakeSettingsStore struct {
	mu    sync.Mutex
	cfg   settings.Settings
	saved bool
}

func (s *fakeSettingsStore) Load() (settings.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.saved {
		return settings.Defaults(), nil
	}
	return s.cfg, nil
}

func (s *fakeSettingsStore) Save(cfg settings.Settings) error {
	s.mu.Lock()
	s.cfg = cfg
	s.saved = true
	s.mu.Unlock()
	return nil
}

func (s *fakeSettingsStore) snapshot() (settings.Settings, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, s.saved
}

type fakeLoginClient struct {
	mu       sync.Mutex
	username string
	password string
	result   *api.LoginResult
	err      error
}

func (c *fakeLoginClient) Login(_ context.Context, username, password string) (*api.LoginResult, error) {
	c.mu.Lock()
	c.username = username
	c.password = password
	c.mu.Unlock()
	if c.err != nil {
		return nil, c.err
	}
	return c.result, nil
}

type fakeAgentRuntime struct {
	mu              sync.Mutex
	opts            runtime.Options
	connectErr      error
	disconnectCalls int
}

func (f *fakeAgentRuntime) Connect(context.Context) error {
	f.mu.Lock()
	opts := f.opts
	err := f.connectErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if opts.OnState != nil {
		opts.OnState(runtime.State{Connecting: true})
		opts.OnState(runtime.State{
			Connected: true,
			Agents:    []runtime.AgentState{{AgentID: "local:E001:codex", Profile: "codex", Name: "本机 Codex"}},
		})
	}
	return nil
}

func (f *fakeAgentRuntime) Disconnect() {
	f.mu.Lock()
	f.disconnectCalls++
	f.mu.Unlock()
}

func (f *fakeAgentRuntime) State() runtime.State { return runtime.State{} }

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待条件超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newTestApp() (*app, *fakeCredStore, *fakeSettingsStore) {
	creds := &fakeCredStore{}
	settingsStore := &fakeSettingsStore{}
	return newApp(creds, settingsStore, "/tmp/buibui-local-agent-test", "", logbook.New(500)), creds, settingsStore
}

func fillLogin(a *app, client *fakeLoginClient) {
	a.serverURL = "http://127.0.0.1:8765/"
	a.username = "E001"
	a.password = "secret"
	a.newClient = func(string) loginClient { return client }
}

func loginThroughUI(t *testing.T, tt *ui.Tester, a *app) {
	t.Helper()
	tt.Frame()
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.session != nil && !a.busy
	})
}

func TestLoginViewShowsFieldsAndRequiresInput(t *testing.T) {
	a, _, _ := newTestApp()
	tt := ui.NewTester(a.view, 560, 420)
	for _, text := range []string{"Buibui 本机 Agent", "服务端地址", "账号", "密码", "登录"} {
		if !tt.HasText(text) {
			t.Fatalf("登录页缺少 %q; texts=%q", text, tt.Texts())
		}
	}

	tt.Frame()
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("请填写服务端地址、账号和密码") {
		t.Fatalf("应提示必填项，texts=%q", tt.Texts())
	}
}

func TestLoginSuccessShowsAgentPageAndLogoutClears(t *testing.T) {
	a, creds, _ := newTestApp()
	client := &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001", ExpiresAt: 123456}}
	fillLogin(a, client)

	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)
	client.mu.Lock()
	gotUser, gotPass := client.username, client.password
	client.mu.Unlock()
	if gotUser != "E001" || gotPass != "secret" {
		t.Fatalf("登录请求 = %q/%q", gotUser, gotPass)
	}
	cred, ok := creds.saved()
	if !ok || cred.BaseURL != "http://127.0.0.1:8765" || cred.UserID != "E001" || cred.Token != "tk-1" {
		t.Fatalf("保存的凭证 = %+v ok=%v", cred, ok)
	}

	tt.Frame()
	for _, text := range []string{"已登录：E001", "连接服务端", "Agent Profile", "Profile ID", "退出登录"} {
		if !tt.HasText(text) {
			t.Fatalf("主页面缺少 %q; texts=%q", text, tt.Texts())
		}
	}

	if err := tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.session == nil
	})
	if _, ok := creds.saved(); ok {
		t.Fatal("退出登录后应清空本地凭证")
	}
	tt.Frame()
	if !tt.HasText("服务端地址") {
		t.Fatalf("退出登录后应回到登录页，texts=%q", tt.Texts())
	}
}

func TestLoginFailureShowsServerMessage(t *testing.T) {
	a, _, _ := newTestApp()
	a.username = "E001"
	a.password = "wrong"
	a.newClient = func(string) loginClient {
		return &fakeLoginClient{err: errors.New("账号或密码错误")}
	}

	tt := ui.NewTester(a.view, 560, 420)
	tt.Frame()
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return !a.busy && a.errText != ""
	})
	tt.Frame()
	if !tt.HasText("账号或密码错误") {
		t.Fatalf("应显示服务端错误，texts=%q", tt.Texts())
	}
}

func TestLoginRejectsMalformedServerURL(t *testing.T) {
	a, _, _ := newTestApp()
	a.serverURL = "127.0.0.1:8765"
	a.username = "E001"
	a.password = "secret"

	tt := ui.NewTester(a.view, 560, 420)
	tt.Frame()
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "|"), "服务端地址需形如") {
		t.Fatalf("应提示服务端地址格式，texts=%q", tt.Texts())
	}
}

func TestConnectAndDisconnectAgentRuntime(t *testing.T) {
	a, _, _ := newTestApp()
	client := &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}}
	fillLogin(a, client)
	a.skillDir = "/tmp/buibui-local-agent-skills"
	fakeRT := &fakeAgentRuntime{}
	a.newRuntime = func(opts runtime.Options) agentRuntime {
		fakeRT.mu.Lock()
		fakeRT.opts = opts
		fakeRT.mu.Unlock()
		return fakeRT
	}

	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)

	tt.Frame()
	if err := tt.Click("连接服务端"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.connStat.Connected
	})
	fakeRT.mu.Lock()
	opts := fakeRT.opts
	fakeRT.mu.Unlock()
	if opts.BaseURL != "http://127.0.0.1:8765" || opts.Token != "tk-1" || opts.UserID != "E001" ||
		len(opts.Settings.Profiles) == 0 || opts.Settings.Profiles[0].ID != "codex" ||
		opts.SkillDir != "/tmp/buibui-local-agent-skills" {
		t.Fatalf("运行时参数 = %+v", opts)
	}
	tt.Frame()
	for _, text := range []string{"已连接服务端", "local:E001:codex", "断开连接"} {
		if !tt.HasText(text) {
			t.Fatalf("已连接页面缺少 %q; texts=%q", text, tt.Texts())
		}
	}

	if err := tt.Click("断开连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		fakeRT.mu.Lock()
		defer fakeRT.mu.Unlock()
		return fakeRT.disconnectCalls == 1
	})
	tt.Frame()
	if !tt.HasText("未连接服务端") || !tt.HasText("连接服务端") {
		t.Fatalf("断开后应回到未连接状态，texts=%q", tt.Texts())
	}
}

func TestConnectFailureShowsError(t *testing.T) {
	a, _, _ := newTestApp()
	fillLogin(a, &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}})
	a.newRuntime = func(runtime.Options) agentRuntime {
		return &fakeAgentRuntime{connectErr: errors.New("codex 启动失败")}
	}

	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)
	tt.Frame()
	if err := tt.Click("连接服务端"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("codex 启动失败") {
		t.Fatalf("应显示连接失败原因，texts=%q", tt.Texts())
	}
}

func TestProfileEditingAndSaving(t *testing.T) {
	a, _, settingsStore := newTestApp()
	fillLogin(a, &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}})
	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)

	tt.Frame()
	if err := tt.Click("新增 Profile"); err != nil {
		t.Fatal(err)
	}
	if len(a.cfg.Profiles) != 2 || a.draft.ID != "profile-2" {
		t.Fatalf("新增 profile 后配置 = %+v draft=%+v", a.cfg.Profiles, a.draft)
	}
	a.draft.Name = "工作 Codex"
	a.draft.SkillDir = "/Users/me/skills"
	tt.Frame()
	if err := tt.Click("保存配置"); err != nil {
		t.Fatal(err)
	}
	saved, ok := settingsStore.snapshot()
	if !ok || len(saved.Profiles) != 2 || saved.Profiles[1].ID != "profile-2" || saved.Profiles[1].Name != "工作 Codex" ||
		saved.Profiles[1].SkillDir != "/Users/me/skills" {
		t.Fatalf("保存的配置 = %+v ok=%v", saved, ok)
	}

	// 非法 / 重复 ID 拒绝保存
	a.draft.ID = "bad id"
	tt.Frame()
	if a.saveSettings() {
		t.Fatal("非法 ID 不应保存成功")
	}
	a.draft.ID = "codex"
	tt.Frame()
	if a.saveSettings() {
		t.Fatal("重复 ID 不应保存成功")
	}
	a.draft.ID = "profile-2"
	a.draft.Name = "工作 Codex"
	tt.Frame()
	if err := tt.Click("删除当前"); err != nil {
		t.Fatal(err)
	}
	if len(a.cfg.Profiles) != 1 || a.draft.ID != "codex" {
		t.Fatalf("删除后配置 = %+v draft=%+v", a.cfg.Profiles, a.draft)
	}
	if len(a.cfg.Profiles) == 1 {
		a.deleteProfile()
		if a.errText == "" {
			t.Fatal("只剩一个 profile 时删除应报错")
		}
	}
}

func TestProfileBrowseFileAndDirectory(t *testing.T) {
	a, _, _ := newTestApp()
	fillLogin(a, &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}})
	gotDirectory := false
	a.pickFile = func(_, _ string, directory bool, onPick func(string)) {
		gotDirectory = directory
		if directory {
			onPick("/Users/me/work")
			return
		}
		onPick("/opt/homebrew/bin/codex")
	}

	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)

	tt.Frame()
	if err := tt.Click("选择文件"); err != nil {
		t.Fatal(err)
	}
	if gotDirectory || a.draft.CodexBin != "/opt/homebrew/bin/codex" {
		t.Fatalf("选择 Codex 文件后 draft=%+v directory=%v", a.draft, gotDirectory)
	}

	tt.Frame()
	if err := tt.Click("选择目录"); err != nil {
		t.Fatal(err)
	}
	if !gotDirectory || a.draft.WorkDir != "/Users/me/work" {
		t.Fatalf("选择目录后 draft=%+v directory=%v", a.draft, gotDirectory)
	}

	gotDirectory = false
	a.pickFile = func(_, _ string, directory bool, onPick func(string)) {
		gotDirectory = directory
		if directory {
			onPick("/Users/me/skills")
		}
	}
	tt.Frame()
	if err := tt.Click("选择技能目录"); err != nil {
		t.Fatal(err)
	}
	if !gotDirectory || a.draft.SkillDir != "/Users/me/skills" {
		t.Fatalf("选择技能目录后 draft=%+v directory=%v", a.draft, gotDirectory)
	}

	// 取消选择不修改原值
	a.pickFile = func(string, string, bool, func(string)) {}
	tt.Frame()
	if err := tt.Click("选择文件"); err != nil {
		t.Fatal(err)
	}
	if a.draft.CodexBin != "/opt/homebrew/bin/codex" {
		t.Fatalf("取消选择后不应修改路径: %+v", a.draft)
	}
}

func TestMainPageSwitchesBetweenAgentAndTwin(t *testing.T) {
	a, _, _ := newTestApp()
	fillLogin(a, &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}})
	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)

	tt.Frame()
	if !tt.HasText("Agent Profile") || tt.HasText("启用数字分身（本机 runner 拉起页面执行器）") {
		t.Fatalf("登录后应默认显示 Agent 配置页，texts=%q", tt.Texts())
	}

	if err := tt.Click("数字分身"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != views.PageTwin || !tt.HasText("启用数字分身（本机 runner 拉起页面执行器）") || tt.HasText("Agent Profile") {
		t.Fatalf("切到数字分身页失败 page=%q texts=%q", a.page, tt.Texts())
	}

	if err := tt.Click("Agent 配置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != views.PageAgent || !tt.HasText("Agent Profile") {
		t.Fatalf("切回 Agent 配置页失败 page=%q texts=%q", a.page, tt.Texts())
	}
}

func TestLogPageShowsLogsAndClear(t *testing.T) {
	a, _, _ := newTestApp()
	fillLogin(a, &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}})
	tt := ui.NewTester(a.view, 900, 1400)
	loginThroughUI(t, tt, a)

	_, _ = a.logs.Write([]byte("2026/12/23 14:00:00 INFO turn.start reqID=req-1 content=你好\n"))
	_, _ = a.logs.Write([]byte("2026/12/23 14:00:01 WARN turn.completed reqID=req-1 error=boom\n"))

	tt.Frame()
	if err := tt.Click("日志"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != views.PageLog {
		t.Fatalf("应切到日志页 page=%q", a.page)
	}
	for _, text := range []string{"turn.start", "turn.completed", "INFO", "WARN"} {
		if !tt.HasText(text) {
			t.Fatalf("日志页缺少 %q; texts=%q", text, tt.Texts())
		}
	}

	if err := tt.Click("清空日志"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("暂无日志") {
		t.Fatalf("清空后应显示空态，texts=%q", tt.Texts())
	}
}

func TestTwinRunnerSettingsValidateSaveAndBrowse(t *testing.T) {
	a, _, settingsStore := newTestApp()
	fillLogin(a, &fakeLoginClient{result: &api.LoginResult{Token: "tk-1", UserID: "E001"}})
	tt := ui.NewTester(a.view, 900, 2000)
	loginThroughUI(t, tt, a)

	tt.Frame()
	if err := tt.Click("数字分身"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("启用数字分身（本机 runner 拉起页面执行器）"); err != nil {
		t.Fatal(err)
	}
	if !a.cfg.RunnerEnabled {
		t.Fatal("勾选后应启用数字分身")
	}
	if a.saveSettings() {
		t.Fatal("未填前端地址不应保存成功")
	}
	if !strings.Contains(a.errText, "前端地址") {
		t.Fatalf("错误提示 = %q", a.errText)
	}

	a.cfg.FrontendURL = "not-a-url"
	tt.Frame()
	if a.saveSettings() {
		t.Fatal("非法前端地址不应保存成功")
	}

	a.cfg.FrontendURL = "http://127.0.0.1:5173"
	a.cfg.TwinProfile = "codex"
	gotDirectory := true
	a.pickFile = func(_, _ string, directory bool, onPick func(string)) {
		gotDirectory = directory
		onPick("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}
	tt.Frame()
	if err := tt.Click("选择浏览器"); err != nil {
		t.Fatal(err)
	}
	if gotDirectory {
		t.Fatal("选择浏览器应使用文件选择器")
	}
	if a.cfg.BrowserPath != "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" {
		t.Fatalf("浏览器路径 = %q", a.cfg.BrowserPath)
	}

	tt.Frame()
	if err := tt.Click("保存配置"); err != nil {
		t.Fatal(err)
	}
	saved, ok := settingsStore.snapshot()
	if !ok || !saved.RunnerEnabled || saved.FrontendURL != "http://127.0.0.1:5173" ||
		saved.TwinProfile != "codex" || saved.BrowserPath == "" {
		t.Fatalf("保存的数字分身配置 = %+v ok=%v", saved, ok)
	}
}
