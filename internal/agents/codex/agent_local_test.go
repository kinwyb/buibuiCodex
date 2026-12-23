package codex

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// fakeRPC 记录 Agent 发往 app-server 的应答，用于验证 LocalAgent 复用 Agent 的控制逻辑。
type fakeRPC struct {
	responses []fakeResponse
}

type fakeResponse struct {
	id     any
	result any
}

func (f *fakeRPC) Connect(string, string) error { return nil }
func (f *fakeRPC) Call(context.Context, rpcitem.ClientRequestMethod, any, any) error {
	return nil
}
func (f *fakeRPC) Response(id any, result any) error {
	f.responses = append(f.responses, fakeResponse{id: id, result: result})
	return nil
}
func (f *fakeRPC) Close()                               {}
func (f *fakeRPC) Requests() <-chan *rpcitem.RPCRequest { return nil }
func (f *fakeRPC) Done() <-chan struct{}                { return nil }

func TestLocalAgentThreadStartParams(t *testing.T) {
	local := NewLocalAgent(LocalConfig{
		Name:    "codex",
		WorkDir: "/Users/me/project",
		Model:   "gpt-local",
	})
	params := local.threadStartParams()
	if params.Workspace != "/Users/me/project" {
		t.Fatalf("workspace = %q", params.Workspace)
	}
	if params.Cwd != "/Users/me/project" {
		t.Fatalf("cwd = %q，codex 0.175 以 cwd 作为线程工作目录", params.Cwd)
	}
	if params.Config == nil || params.Config.Model != "gpt-local" {
		t.Fatalf("config = %+v", params.Config)
	}
	if params.ModelProvider != "" || len(params.Config.ModelProviders) != 0 {
		t.Fatalf("本机默认不应强制供应商: provider=%q providers=%+v", params.ModelProvider, params.Config.ModelProviders)
	}

	withProvider := NewLocalAgent(LocalConfig{
		Name:         "codex",
		WorkDir:      "/tmp/project",
		Model:        "gpt-5",
		ProviderName: "openai",
		APIBaseURL:   "https://api.example.test/v1",
		APIKey:       "sk-local",
	})
	p2 := withProvider.threadStartParams()
	if p2.ModelProvider != "openai" ||
		p2.Config.OpenAIBaseURL != "https://api.example.test/v1" ||
		p2.Config.OpenAIAPIKey != "sk-local" ||
		p2.Config.ModelProviders["openai"].EnvKey != "OPENAI_API_KEY_openai" {
		t.Fatalf("显式供应商参数 = %+v config=%+v", p2, p2.Config)
	}
}

func TestLocalAgentRegistersDynamicToolsOnCore(t *testing.T) {
	local := NewLocalAgent(LocalConfig{Name: "codex", WorkDir: t.TempDir()})
	local.RegisterTool("ui", "界面工具", tools.NewBaseTool("ui_observe", "取快照", tools.ToolInput{}, nil))
	groups := local.core.dynamicTools()
	if len(groups) != 1 || groups[0].Name != "heldiamui" || len(groups[0].Tools) != 1 || groups[0].Tools[0].Name != "ui_observe" {
		t.Fatalf("dynamic tools = %+v", groups)
	}
}

func TestLocalAgentReusesAgentApprovalAndUserInput(t *testing.T) {
	local := NewLocalAgent(LocalConfig{Name: "codex", WorkDir: t.TempDir()})
	rpcConn := &fakeRPC{}
	local.core.client = &client{conn: rpcConn}
	local.core.isInit = true

	if err := local.Approve(42, messages.ApprovalAccept); err != nil {
		t.Fatalf("Approve error = %v", err)
	}
	if err := local.AnswerUserInput("q-1", map[string][]string{"id": {"A"}}); err != nil {
		t.Fatalf("AnswerUserInput error = %v", err)
	}
	if len(rpcConn.responses) != 2 {
		t.Fatalf("responses = %+v", rpcConn.responses)
	}
	if rpcConn.responses[0].id != 42 {
		t.Fatalf("approval response id = %v", rpcConn.responses[0].id)
	}
	if rpcConn.responses[1].id != "q-1" {
		t.Fatalf("user input response id = %v", rpcConn.responses[1].id)
	}
}

func TestLocalAgentInitFailsWhenBinaryMissing(t *testing.T) {
	local := NewLocalAgent(LocalConfig{
		Name:       "codex",
		BinPath:    "/nonexistent/buibui-codex",
		ListenAddr: "127.0.0.1:1",
		WorkDir:    t.TempDir(),
	})
	if err := local.Init(); err == nil {
		t.Fatal("codex 可执行文件不存在时应返回启动错误")
	}
}
