package codex

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type rpcCall struct {
	method rpcitem.ClientRequestMethod
	params any
}

type recordedResponse struct {
	id     any
	result any
}

// stubRPC 用内存通道模拟 app-server 的 JSON-RPC 连接。
type stubRPC struct {
	mu        sync.Mutex
	calls     []rpcCall
	responses []recordedResponse
	requests  chan *rpcitem.RPCRequest
	done      chan struct{}
	closeOnce sync.Once
	onCall    func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error
}

func newStubRPC() *stubRPC {
	return &stubRPC{
		requests: make(chan *rpcitem.RPCRequest, 16),
		done:     make(chan struct{}),
	}
}

func (s *stubRPC) Connect(string, string) error { return nil }

func (s *stubRPC) Call(ctx context.Context, method rpcitem.ClientRequestMethod, params any, result any) error {
	s.mu.Lock()
	s.calls = append(s.calls, rpcCall{method: method, params: params})
	onCall := s.onCall
	s.mu.Unlock()
	if onCall != nil {
		return onCall(ctx, method, params, result)
	}
	return nil
}

func (s *stubRPC) Response(id any, result any) error {
	s.mu.Lock()
	s.responses = append(s.responses, recordedResponse{id: id, result: result})
	s.mu.Unlock()
	return nil
}

func (s *stubRPC) Close() {
	s.closeOnce.Do(func() { close(s.done) })
}

func (s *stubRPC) Requests() <-chan *rpcitem.RPCRequest { return s.requests }
func (s *stubRPC) Done() <-chan struct{}                { return s.done }

func (s *stubRPC) push(method string, id any, params any) {
	raw, err := json.Marshal(params)
	if err != nil {
		panic(err)
	}
	s.requests <- &rpcitem.RPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: raw}
}

func (s *stubRPC) callsOf(method rpcitem.ClientRequestMethod) []rpcCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []rpcCall
	for _, c := range s.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func (s *stubRPC) recordedResponses() []recordedResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedResponse(nil), s.responses...)
}

func setResult(result, v any) error {
	if result == nil || v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func newTestClient(t *testing.T, conn rpc) *client {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c := &client{
		conn:      conn,
		ctx:       ctx,
		cancel:    cancel,
		threadSub: make(map[string]clientEventHandler),
	}
	go c.requestLoop()
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func newTestAgent(c *client) *Agent {
	a := NewAgent(&agents.AgentConfig{
		Name:         "codex",
		ProviderName: "test-provider",
		Model:        "gpt-test",
		WorkSpace:    "/tmp/test-workspace",
		Provider: &agents.ProviderConfig{
			APIBaseURL: "http://127.0.0.1:1/v1",
			APIKey:     "sk-test",
		},
	})
	a.client = c
	a.isInit = true
	c.RegisterDefaultEventHandler(a.clientEvent)
	return a
}

func newTestMessage() *common.AgentMessage {
	input := &messages.InputMessage{
		ID:      "req-1",
		Content: "你好",
		Sender: &messages.Sender{
			Session:   "session-1",
			Channel:   "ws",
			AccountID: "acc",
			ChatID:    "chat-1",
			SenderID:  "user-1",
		},
		Metadata: messages.NewMetaData(),
	}
	return common.NewAgentMessage(input)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}
