package runtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/driver"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/runner"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type fakeDriver struct {
	mu         sync.Mutex
	started    bool
	closed     bool
	skills     []messages.Skill
	boundTools []agentprotocol.ToolDefinition
	toolCalls  int
	invoker    driver.ToolInvoker
	startTurn  func(ctx context.Context, req driver.TurnRequest, emit driver.Emit) error
}

func (d *fakeDriver) Capabilities() []string {
	return []string{agentprotocol.CapTurn, agentprotocol.CapTool}
}
func (d *fakeDriver) Start(context.Context) error {
	d.mu.Lock()
	d.started = true
	d.mu.Unlock()
	return nil
}
func (d *fakeDriver) Skills(context.Context) ([]messages.Skill, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.skills, nil
}
func (d *fakeDriver) SetServerTools(defs []agentprotocol.ToolDefinition, invoker driver.ToolInvoker) {
	d.mu.Lock()
	d.boundTools = defs
	d.toolCalls++
	d.invoker = invoker
	d.mu.Unlock()
}
func (d *fakeDriver) StartTurn(ctx context.Context, req driver.TurnRequest, emit driver.Emit) error {
	return d.startTurn(ctx, req, emit)
}
func (d *fakeDriver) Steer(context.Context, string, string) error    { return nil }
func (d *fakeDriver) Cancel(context.Context, string) error           { return nil }
func (d *fakeDriver) Approve(any, messages.ApprovalDecision) error   { return nil }
func (d *fakeDriver) AnswerUserInput(any, map[string][]string) error { return nil }
func (d *fakeDriver) Close() error                                   { d.mu.Lock(); d.closed = true; d.mu.Unlock(); return nil }

func waitRuntime(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待条件超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRuntimeHandlesTurnMediaSkillsAndToolCall(t *testing.T) {
	frames := make(chan *agentprotocol.Envelope, 16)
	helloCh := make(chan *agentprotocol.Hello, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ws/agent/files/file-1":
			if r.Header.Get("Authorization") != "Bearer tk-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte("hello-file"))
		case "/ws/agent":
			up := websocket.Upgrader{}
			conn, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			env, err := agentprotocol.Decode(raw)
			if err != nil || env.Type != agentprotocol.TypeHello {
				return
			}
			var hello agentprotocol.Hello
			_ = env.DecodeData(&hello)
			helloCh <- &hello

			ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
			ack.WithData(&agentprotocol.HelloAck{
				UserID:   "u1",
				ViewerID: "twin-u1",
				Agents: []agentprotocol.AgentBinding{{
					Profile: "codex",
					AgentID: "local:u1:codex",
					Tools: []agentprotocol.ToolDefinition{{
						Namespace:   "ui",
						Name:        "ui_observe",
						Description: "取快照",
						Input:       common.ToolInput{Type: "object"},
					}},
				}},
			})
			_ = conn.WriteJSON(ack)

			// 服务端主动发起一轮：带文件与技能
			start := agentprotocol.NewEnvelope(agentprotocol.TypeTurnStart)
			start.AgentID = "local:u1:codex"
			start.ReqID = "req-1"
			start.WithData(&agentprotocol.TurnStart{
				SessionID: "s-1",
				ThreadID:  "th-1",
				Content:   "你好",
				Media: []agentprotocol.MediaRef{{
					FileID: "file-1", Name: "a.txt", Size: 10, Mime: "text/plain", Type: messages.MediaTypeFile,
				}},
				Skills:   []string{"digital-twin-response"},
				Metadata: messages.NewMetaData(),
			})
			_ = conn.WriteJSON(start)
			for {
				_, raw, err := conn.ReadMessage()
				if err != nil {
					return
				}
				env, err := agentprotocol.Decode(raw)
				if err != nil {
					continue
				}
				frames <- env
				if env.Type == agentprotocol.TypeToolCall {
					var call agentprotocol.ToolCall
					_ = env.DecodeData(&call)
					result := agentprotocol.NewEnvelope(agentprotocol.TypeToolResult)
					result.AgentID = env.AgentID
					result.ReqID = env.ReqID
					result.WithData(&agentprotocol.ToolResult{CallID: call.CallID, Result: "tool-result"})
					_ = conn.WriteJSON(result)
				}
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	var mu sync.Mutex
	var gotReq driver.TurnRequest
	var mediaContent string
	var toolResult string
	var toolErr error
	fake := &fakeDriver{skills: []messages.Skill{{Name: "digital-twin-response", Path: "/skills/digital-twin-response", Enabled: true}}}
	fake.startTurn = func(ctx context.Context, req driver.TurnRequest, emit driver.Emit) error {
		mu.Lock()
		gotReq = req
		if len(req.Media) > 0 {
			data, _ := os.ReadFile(req.Media[0].URL)
			mediaContent = string(data)
		}
		mu.Unlock()

		ev := messages.NewEvent(messages.EventMessageDelta)
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
		emit(ev)

		fake.mu.Lock()
		invoker := fake.invoker
		fake.mu.Unlock()
		res, err := invoker.CallTool(ctx, req.ReqID, "ui_observe", map[string]any{"k": "v"})
		mu.Lock()
		toolResult, toolErr = res, err
		mu.Unlock()
		return nil
	}

	logs := &logBuffer{}
	rt := New(Options{
		BaseURL:  server.URL,
		Token:    "tk-1",
		UserID:   "u1",
		Settings: settings.Settings{DefaultProfile: "codex", Profiles: []settings.Profile{{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true}}},
		FilesDir: t.TempDir(),
		Logger:   slog.New(slog.NewTextHandler(logs, nil)),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return fake, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Connect(ctx); err != nil {
		t.Fatalf("Connect error = %v", err)
	}
	defer rt.Disconnect()

	waitRuntime(t, func() bool { return rt.State().Connected })
	hello := <-helloCh
	if len(hello.Agents) != 1 || hello.Agents[0].Profile != "codex" ||
		len(hello.Agents[0].Skills) != 1 || hello.Agents[0].Default != true {
		t.Fatalf("hello agents = %+v", hello.Agents)
	}

	var gotEvent, gotCompleted, gotToolCall bool
	deadline := time.After(3 * time.Second)
	for !(gotEvent && gotToolCall && gotCompleted) {
		select {
		case env := <-frames:
			switch env.Type {
			case agentprotocol.TypeTurnEvent:
				gotEvent = true
			case agentprotocol.TypeToolCall:
				gotToolCall = true
			case agentprotocol.TypeTurnCompleted:
				gotCompleted = true
			}
		case <-deadline:
			t.Fatalf("等待帧超时: event=%v tool=%v completed=%v", gotEvent, gotToolCall, gotCompleted)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if gotReq.Content != "你好" || gotReq.ThreadID != "th-1" || gotReq.SessionID != "s-1" ||
		len(gotReq.Skills) != 1 || gotReq.Skills[0].Name != "digital-twin-response" {
		t.Fatalf("driver request = %+v", gotReq)
	}
	if mediaContent != "hello-file" {
		t.Fatalf("媒体文件内容 = %q", mediaContent)
	}
	if toolErr != nil || toolResult != "tool-result" {
		t.Fatalf("tool call = %q err=%v", toolResult, toolErr)
	}
	out := logs.String()
	for _, want := range []string{"turn.start", "tool.call", "tool.result", "turn.completed", "服务端握手完成"} {
		if !strings.Contains(out, want) {
			t.Fatalf("运行日志缺少 %q: %s", want, out)
		}
	}
	if strings.Contains(out, "type=message_delta") {
		t.Fatalf("增量事件不应写入运行日志: %s", out)
	}
}

func TestRuntimeRegistersServerToolsOnceAcrossReconnect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
		ack.WithData(&agentprotocol.HelloAck{
			UserID: "u1",
			Agents: []agentprotocol.AgentBinding{{
				Profile: "codex",
				AgentID: "local:u1:codex",
				Tools: []agentprotocol.ToolDefinition{{
					Namespace: "ui", Name: "ui_observe", Input: common.ToolInput{Type: "object"},
				}},
			}},
		})
		_ = conn.WriteJSON(ack)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	fake := &fakeDriver{}
	rt := New(Options{
		BaseURL:  server.URL,
		Token:    "tk-1",
		UserID:   "u1",
		Settings: settings.Settings{DefaultProfile: "codex", Profiles: []settings.Profile{{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true}}},
		FilesDir: t.TempDir(),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return fake, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Connect(ctx); err != nil {
		t.Fatalf("Connect error = %v", err)
	}
	defer rt.Disconnect()

	waitRuntime(t, func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.toolCalls == 1
	})

	// 自动重连后服务端会重新下发 hello.ack，同名动态工具不应重复注册
	rt.OnHelloAck(&agentprotocol.HelloAck{
		UserID: "u1",
		Agents: []agentprotocol.AgentBinding{{
			Profile: "codex",
			AgentID: "local:u1:codex",
			Tools: []agentprotocol.ToolDefinition{{
				Namespace: "ui", Name: "ui_observe", Input: common.ToolInput{Type: "object"},
			}},
		}},
	})
	fake.mu.Lock()
	calls := fake.toolCalls
	fake.mu.Unlock()
	if calls != 1 {
		t.Fatalf("SetServerTools 调用次数 = %d, want 1", calls)
	}
}

type fakeTwinRunner struct {
	mu       sync.Mutex
	opened   []runner.OpenOptions
	closes   int
	sessions []runner.Session
}

func (f *fakeTwinRunner) Open(_ context.Context, opts runner.OpenOptions) error {
	f.mu.Lock()
	f.opened = append(f.opened, opts)
	f.mu.Unlock()
	return nil
}

func (f *fakeTwinRunner) Close(context.Context) error {
	f.mu.Lock()
	f.closes++
	f.mu.Unlock()
	return nil
}

func (f *fakeTwinRunner) Sessions() []runner.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runner.Session(nil), f.sessions...)
}

func TestRuntimeRunsTwinExecutorFrames(t *testing.T) {
	sessionResult := make(chan *agentprotocol.Envelope, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
		ack.WithData(&agentprotocol.HelloAck{
			UserID:   "u1",
			ViewerID: "twin-u1",
			Agents:   []agentprotocol.AgentBinding{{Profile: "codex", AgentID: "local:u1:codex"}},
		})
		_ = conn.WriteJSON(ack)

		open := agentprotocol.NewEnvelope(agentprotocol.TypeExecutorOpen)
		open.WithData(&agentprotocol.ExecutorOpen{Mode: "action", ViewerID: "twin-u1"})
		_ = conn.WriteJSON(open)

		sessions := agentprotocol.NewEnvelope(agentprotocol.TypeExecutorSessions)
		_ = conn.WriteJSON(sessions)

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			env, err := agentprotocol.Decode(raw)
			if err != nil {
				continue
			}
			if env.Type == agentprotocol.TypeExecutorSessionsResult {
				sessionResult <- env
				closeEnv := agentprotocol.NewEnvelope(agentprotocol.TypeExecutorClose)
				closeEnv.WithData(&agentprotocol.ExecutorClose{Reason: "idle"})
				_ = conn.WriteJSON(closeEnv)
			}
		}
	}))
	defer server.Close()

	fake := &fakeTwinRunner{sessions: []runner.Session{{
		ViewerID: "twin-u1", Mode: "action", State: "open",
		OpenedAt: 1000, LastActiveAt: 2000,
	}}}
	rt := New(Options{
		BaseURL: server.URL, Token: "tk-1", UserID: "u1",
		Settings: settings.Settings{
			DefaultProfile: "codex",
			RunnerEnabled:  true,
			FrontendURL:    "http://frontend.test",
			Profiles:       []settings.Profile{{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true}},
		},
		FilesDir: t.TempDir(),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return &fakeDriver{}, nil
		},
		NewTwinRunner: func(runner.Config) TwinRunner { return fake },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Connect(ctx); err != nil {
		t.Fatalf("Connect error = %v", err)
	}
	defer rt.Disconnect()

	waitRuntime(t, func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.opened) == 1
	})
	fake.mu.Lock()
	opened := fake.opened[0]
	fake.mu.Unlock()
	if opened.Token != "tk-1" || opened.ViewerID != "twin-u1" || opened.Mode != "action" {
		t.Fatalf("打开页面参数 = %+v", opened)
	}

	var env *agentprotocol.Envelope
	select {
	case env = <-sessionResult:
	case <-time.After(3 * time.Second):
		t.Fatal("未收到 executor.sessions.result")
	}
	var data agentprotocol.ExecutorSessionsResult
	if err := env.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	if len(data.Sessions) != 1 || data.Sessions[0].ViewerID != "twin-u1" ||
		data.Sessions[0].OpenedAt != 1000 || data.Sessions[0].State != "open" {
		t.Fatalf("sessions = %+v", data.Sessions)
	}

	waitRuntime(t, func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.closes >= 1
	})
}

func TestRuntimeStagesMediaBySessionAndReusesAcrossTurns(t *testing.T) {
	var downloads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent/files/file-1" {
			http.NotFound(w, r)
			return
		}
		downloads++
		_, _ = w.Write([]byte("hello-file"))
	}))
	defer server.Close()

	filesDir := t.TempDir()
	rt := New(Options{BaseURL: server.URL, Token: "tk-1", FilesDir: filesDir})
	refs := []agentprotocol.MediaRef{{
		FileID: "file-1", Name: "a.txt", Size: int64(len("hello-file")), Mime: "text/plain", Type: messages.MediaTypeFile,
	}}

	media1, err := rt.downloadMedia(context.Background(), "session-1", "req-1", refs)
	if err != nil {
		t.Fatalf("第一轮下载失败: %v", err)
	}
	wantPath := filepath.Join(filesDir, "sessions", "session-1", "file-1", "a.txt")
	if len(media1) != 1 || media1[0].URL != wantPath {
		t.Fatalf("第一轮媒体 = %+v，want path %s", media1, wantPath)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil || string(data) != "hello-file" {
		t.Fatalf("第一轮文件内容 = %q err=%v", data, err)
	}

	// 下一轮同一个 session 继续使用同一个 fileID：路径稳定且不重复下载。
	media2, err := rt.downloadMedia(context.Background(), "session-1", "req-2", refs)
	if err != nil {
		t.Fatalf("第二轮下载失败: %v", err)
	}
	if len(media2) != 1 || media2[0].URL != wantPath {
		t.Fatalf("第二轮媒体 = %+v，应复用 %s", media2, wantPath)
	}
	if downloads != 1 {
		t.Fatalf("同一会话同一文件不应重复下载，downloads=%d", downloads)
	}

	// 复用服务端 agent 的 files.Clean：超过 TTL 的暂存文件和空目录会被回收。
	oldDir := filepath.Join(filesDir, "sessions", "old-session")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(oldDir, "old.txt")
	if err := os.WriteFile(oldFile, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-files.DefaultTTL - time.Minute)
	if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if removed := files.Clean(filesDir, files.DefaultTTL, time.Now()); removed != 1 {
		t.Fatalf("files.Clean 应删除 1 个过期文件，实际 %d", removed)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("过期 session 暂存应被清理: %v", err)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("当前 session 暂存不应被清理: %v", err)
	}
}

func TestRuntimeLocalFilesBrowseAndRead(t *testing.T) {
	workDir := t.TempDir()
	filesDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	var uploadedName, uploadedContent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent/files" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		data, _ := io.ReadAll(file)
		uploadedName = header.Filename
		uploadedContent = string(data)
		_, _ = fmt.Fprintf(w, `{"items":[{"id":"file-1","name":%q,"size":%d,"url":"/ws/files/file-1"}]}`, header.Filename, len(data))
	}))
	defer server.Close()

	p := settings.Profile{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true, WorkDir: workDir}
	rt := New(Options{
		BaseURL:  server.URL,
		Token:    "tk-1",
		UserID:   "u1",
		Settings: settings.Settings{DefaultProfile: "codex", Profiles: []settings.Profile{p}},
		FilesDir: filesDir,
	})
	rt.profiles["codex"] = driverEntry{profile: p, drv: &fakeDriver{}}
	rt.OnHelloAck(&agentprotocol.HelloAck{Agents: []agentprotocol.AgentBinding{{Profile: "codex", AgentID: "local:u1:codex"}}})
	env := &agentprotocol.Envelope{AgentID: "local:u1:codex"}

	list := rt.OnFilesList(env, agentprotocol.FilesListRequest{Path: "/workspace"})
	if list.Error != nil || list.Path != "/workspace" || len(list.Roots) != 2 {
		t.Fatalf("FilesList = %+v", list)
	}
	foundFile, foundDir := false, false
	for _, item := range list.Items {
		switch item.Name {
		case "a.txt":
			foundFile = true
		case "docs":
			foundDir = item.IsDir
		}
	}
	if !foundFile || !foundDir {
		t.Fatalf("目录项 = %+v", list.Items)
	}

	tmpEmpty := rt.OnFilesList(env, agentprotocol.FilesListRequest{Path: "/tmp"})
	if tmpEmpty.Error != nil || len(tmpEmpty.Roots) != 2 || tmpEmpty.Items == nil || len(tmpEmpty.Items) != 0 {
		t.Fatalf("空 tmp 目录应返回非 nil 空数组，实际 %+v", tmpEmpty)
	}

	stat := rt.OnFilesStat(env, agentprotocol.FilesStatRequest{Path: "/workspace/a.txt"})
	if stat.Error != nil || stat.Entry == nil || stat.Entry.Size != 5 {
		t.Fatalf("FilesStat = %+v", stat)
	}

	read := rt.OnFilesRead(env, agentprotocol.FilesReadRequest{Path: "/workspace/a.txt"})
	if read.Error != nil || read.FileID != "file-1" || read.Entry == nil || read.Entry.Name != "a.txt" {
		t.Fatalf("FilesRead = %+v", read)
	}
	if uploadedName != "a.txt" || uploadedContent != "hello" {
		t.Fatalf("上传内容 = name %q content %q", uploadedName, uploadedContent)
	}

	empty := rt.OnFilesRead(env, agentprotocol.FilesReadRequest{Path: "/workspace/empty.txt"})
	if empty.Error != nil || empty.FileID != "" || empty.Entry == nil || empty.Entry.Size != 0 {
		t.Fatalf("空文件读取 = %+v", empty)
	}

	outside := rt.OnFilesList(env, agentprotocol.FilesListRequest{Path: "/etc"})
	if outside.Error == nil || outside.Error.Code != agentprotocol.FileErrOutOfScope {
		t.Fatalf("越界访问应拒绝，实际 %+v", outside)
	}
}

func TestConnectRequiresFrontendURLWhenRunnerEnabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	rt := New(Options{
		BaseURL: server.URL, Token: "tk-1", UserID: "u1",
		Settings: settings.Settings{
			DefaultProfile: "codex",
			RunnerEnabled:  true,
			Profiles:       []settings.Profile{{ID: "codex", Driver: "codex", Enabled: true}},
		},
		FilesDir: t.TempDir(),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return &fakeDriver{}, nil
		},
	})
	if err := rt.Connect(context.Background()); err == nil {
		rt.Disconnect()
		t.Fatal("启用数字分身但未填前端地址时应报错")
	}
}

func waitProtocolFrame(t *testing.T, frames <-chan *agentprotocol.Envelope, typ agentprotocol.Type) *agentprotocol.Envelope {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case env := <-frames:
			if env.Type == typ {
				return env
			}
		case <-deadline:
			t.Fatalf("等待 %s 帧超时", typ)
			return nil
		}
	}
}

func TestRuntimeKeepsTurnAndReplaysOutboxAfterReconnect(t *testing.T) {
	frames := make(chan *agentprotocol.Envelope, 32)
	var mu sync.Mutex
	connIdx := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil { // hello
			return
		}
		mu.Lock()
		connIdx++
		idx := connIdx
		mu.Unlock()
		ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
		ack.WithData(&agentprotocol.HelloAck{
			UserID: "u1",
			Agents: []agentprotocol.AgentBinding{{Profile: "codex", AgentID: "local:u1:codex"}},
		})
		if err := conn.WriteJSON(ack); err != nil {
			return
		}
		if idx == 1 {
			start := agentprotocol.NewEnvelope(agentprotocol.TypeTurnStart)
			start.AgentID = "local:u1:codex"
			start.ReqID = "req-1"
			start.WithData(&agentprotocol.TurnStart{SessionID: "s-1", Content: "你好"})
			if err := conn.WriteJSON(start); err != nil {
				return
			}
		}
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			env, err := agentprotocol.Decode(raw)
			if err != nil || env == nil {
				continue
			}
			frames <- env
			if idx == 1 && env.Type == agentprotocol.TypeTurnEvent {
				_ = conn.Close() // 模拟网络断开
				return
			}
			if idx >= 2 && env.Type == agentprotocol.TypeTurnCompleted {
				ackEnv := agentprotocol.NewEnvelope(agentprotocol.TypeTurnAck)
				ackEnv.ReqID = env.ReqID
				_ = conn.WriteJSON(ackEnv)
			}
		}
	}))
	defer server.Close()

	release := make(chan struct{})
	fake := &fakeDriver{}
	fake.startTurn = func(ctx context.Context, _ driver.TurnRequest, emit driver.Emit) error {
		ev := messages.NewEvent(messages.EventMessageDelta)
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
		emit(ev)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		ev2 := messages.NewEvent(messages.EventMessageDelta)
		ev2.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "线"}
		emit(ev2)
		return nil
	}
	rt := New(Options{
		BaseURL: server.URL, Token: "tk-1", UserID: "u1",
		Settings: settings.Settings{DefaultProfile: "codex", Profiles: []settings.Profile{{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true}}},
		FilesDir: t.TempDir(),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return fake, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Connect(ctx); err != nil {
		t.Fatalf("Connect error = %v", err)
	}
	defer rt.Disconnect()

	first := waitProtocolFrame(t, frames, agentprotocol.TypeTurnEvent)
	if first.Seq != 1 || first.ReqID != "req-1" {
		t.Fatalf("首个事件帧 = %+v", first)
	}
	// 断线后自动重连，outbox 从头重投：同一 ID/Seq 的帧再次到达
	replayed := waitProtocolFrame(t, frames, agentprotocol.TypeTurnEvent)
	if replayed.ID != first.ID || replayed.Seq != 1 {
		t.Fatalf("重投帧 = %+v, want id=%s seq=1", replayed, first.ID)
	}

	close(release)
	second := waitProtocolFrame(t, frames, agentprotocol.TypeTurnEvent)
	var secondData agentprotocol.TurnEvent
	if second.Seq != 2 || second.DecodeData(&secondData) != nil ||
		secondData.Event == nil || secondData.Event.Message == nil || secondData.Event.Message.Content != "线" {
		t.Fatalf("继续产生的事件 = %+v", second)
	}
	done := waitProtocolFrame(t, frames, agentprotocol.TypeTurnCompleted)
	if done.Seq != 3 || done.ReqID != "req-1" {
		t.Fatalf("turn.completed = %+v", done)
	}
	waitRuntime(t, func() bool {
		rt.runMu.Lock()
		defer rt.runMu.Unlock()
		return len(rt.outbox) == 0
	})
}

func TestRuntimeStopsLocalTurnWhenServerAbortsReplay(t *testing.T) {
	frames := make(chan *agentprotocol.Envelope, 32)
	var mu sync.Mutex
	connIdx := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/agent" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		mu.Lock()
		connIdx++
		idx := connIdx
		mu.Unlock()
		ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
		ack.WithData(&agentprotocol.HelloAck{
			UserID: "u1",
			Agents: []agentprotocol.AgentBinding{{Profile: "codex", AgentID: "local:u1:codex"}},
		})
		if err := conn.WriteJSON(ack); err != nil {
			return
		}
		if idx == 1 {
			start := agentprotocol.NewEnvelope(agentprotocol.TypeTurnStart)
			start.AgentID = "local:u1:codex"
			start.ReqID = "req-1"
			start.WithData(&agentprotocol.TurnStart{SessionID: "s-1", Content: "你好"})
			if err := conn.WriteJSON(start); err != nil {
				return
			}
		}
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			env, err := agentprotocol.Decode(raw)
			if err != nil || env == nil {
				continue
			}
			frames <- env
			if env.Type != agentprotocol.TypeTurnEvent {
				continue
			}
			if idx == 1 {
				_ = conn.Close()
				return
			}
			// 模拟服务端宽限期过期/重启：重投的旧轮已不存在
			abort := agentprotocol.NewEnvelope(agentprotocol.TypeTurnAbort)
			abort.AgentID = env.AgentID
			abort.ReqID = env.ReqID
			abort.WithData(&agentprotocol.TurnAbort{Reason: "turn not found"})
			_ = conn.WriteJSON(abort)
		}
	}))
	defer server.Close()

	canceled := make(chan struct{})
	fake := &fakeDriver{}
	fake.startTurn = func(ctx context.Context, _ driver.TurnRequest, emit driver.Emit) error {
		ev := messages.NewEvent(messages.EventMessageDelta)
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
		emit(ev)
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}
	rt := New(Options{
		BaseURL: server.URL, Token: "tk-1", UserID: "u1",
		Settings: settings.Settings{DefaultProfile: "codex", Profiles: []settings.Profile{{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true}}},
		FilesDir: t.TempDir(),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return fake, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Connect(ctx); err != nil {
		t.Fatalf("Connect error = %v", err)
	}
	defer rt.Disconnect()

	_ = waitProtocolFrame(t, frames, agentprotocol.TypeTurnEvent)
	_ = waitProtocolFrame(t, frames, agentprotocol.TypeTurnEvent) // 重连重投
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("服务端 turn.abort 后本地 turn 未取消")
	}
	waitRuntime(t, func() bool {
		rt.runMu.Lock()
		defer rt.runMu.Unlock()
		return len(rt.outbox) == 0
	})
}

func TestRuntimeCancelsTurnAfterDisconnectTimeout(t *testing.T) {
	oldTimeout := disconnectCancelTimeout
	disconnectCancelTimeout = 50 * time.Millisecond
	defer func() { disconnectCancelTimeout = oldTimeout }()

	frames := make(chan *agentprotocol.Envelope, 8)
	var mu sync.Mutex
	connIdx := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		mu.Lock()
		connIdx++
		idx := connIdx
		mu.Unlock()
		if idx > 1 {
			return // 断线后不再接受重连，等本机超时取消
		}
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		ack := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
		ack.WithData(&agentprotocol.HelloAck{
			UserID: "u1",
			Agents: []agentprotocol.AgentBinding{{Profile: "codex", AgentID: "local:u1:codex"}},
		})
		if err := conn.WriteJSON(ack); err != nil {
			return
		}
		start := agentprotocol.NewEnvelope(agentprotocol.TypeTurnStart)
		start.AgentID = "local:u1:codex"
		start.ReqID = "req-1"
		start.WithData(&agentprotocol.TurnStart{SessionID: "s-1", Content: "你好"})
		if err := conn.WriteJSON(start); err != nil {
			return
		}
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			env, err := agentprotocol.Decode(raw)
			if err != nil || env == nil {
				continue
			}
			if env.Type == agentprotocol.TypeTurnEvent {
				frames <- env
				_ = conn.Close()
				return
			}
		}
	}))
	defer server.Close()

	canceled := make(chan struct{})
	fake := &fakeDriver{}
	fake.startTurn = func(ctx context.Context, _ driver.TurnRequest, emit driver.Emit) error {
		ev := messages.NewEvent(messages.EventMessageDelta)
		ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
		emit(ev)
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}
	rt := New(Options{
		BaseURL: server.URL, Token: "tk-1", UserID: "u1",
		Settings: settings.Settings{DefaultProfile: "codex", Profiles: []settings.Profile{{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true}}},
		FilesDir: t.TempDir(),
		NewDriver: func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
			return fake, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Connect(ctx); err != nil {
		t.Fatalf("Connect error = %v", err)
	}
	defer rt.Disconnect()

	_ = waitProtocolFrame(t, frames, agentprotocol.TypeTurnEvent)
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("断线超过等待上限后本地 turn 未取消")
	}
	waitRuntime(t, func() bool {
		rt.runMu.Lock()
		defer rt.runMu.Unlock()
		return len(rt.outbox) == 0
	})
}
