package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
)

// clientEventHandler 异步事件监听函数类型
type clientEventHandler func(event *clientEvent)

type clientEventType string

const (
	EventTypeNotification clientEventType = "notification"
	EventTypeRequest      clientEventType = "request"
)

type clientEvent struct {
	ID       any             `json:"id"`        // request 类型时有效
	ThreadID string          `json:"thread_id"` //threadID
	TurnID   string          `json:"turn_id"`   //turnID
	Type     clientEventType `json:"type"`
	Method   string          `json:"method"` //方法
	RawData  json.RawMessage `json:"raw_data"`
	Raw      any             `json:"-"` //原始数据解析出来的对象
	// mapped 标记该事件已映射为业务帧：落库由业务扩展负责，原始通道不再重复写一遍。
	mapped bool
}

func (e *clientEvent) To[T any]() (T, error) {
	var target T

	// 1. 尝试从 Raw 转换
	if e.Raw != nil {
		// 1.1 精确匹配：Raw 的类型与 T 完全一致 (如 T 是 User 存 User，或 T 是 *User 存 *User)
		if val, ok := e.Raw.(T); ok {
			return val, nil
		}

		// 1.2 情况 A：T 是结构体值 User，但 Raw 中存的是指针 *User
		if ptrVal, ok := e.Raw.(*T); ok && ptrVal != nil {
			return *ptrVal, nil
		}

		// 1.3 情况 B：T 是指针 *User，但 Raw 中存的是结构体值 User (使用反射转换)
		targetVal := reflect.ValueOf(&target).Elem() // 获取 target (即 T 类型) 的 reflect.Value
		if targetVal.Kind() == reflect.Pointer {
			// 获取 T 指向的底层基类型 (例如 *User 对应的 User)
			elemType := targetVal.Type().Elem()
			rawVal := reflect.ValueOf(e.Raw)

			// 检查 Raw 的类型是否正好等于指针指向的底层基类型
			if rawVal.IsValid() && rawVal.Type() == elemType {
				// 动态分配一块内存空间，并将 Raw 的值复制进去
				ptr := reflect.New(elemType)
				ptr.Elem().Set(rawVal)
				// 将新建的指针转换为泛型 T 返回
				return ptr.Interface().(T), nil
			}
		}
	}

	// 2. Raw 转换失败或为 nil，降级通过 RawData 进行反序列化
	if len(e.RawData) > 0 {
		err := json.Unmarshal(e.RawData, &target)
		if err != nil {
			return target, fmt.Errorf("failed to unmarshal RawData to %T: %w", target, err)
		}
		return target, nil
	}

	return target, fmt.Errorf("cannot convert event to %T: Raw is incompatible and RawData is empty", target)
}

type client struct {
	serverURL string
	authToken string
	conn      rpc
	ctx       context.Context
	cancel    context.CancelFunc
	threadMu  sync.Mutex
	threadSub map[string]clientEventHandler
	eHandler  clientEventHandler
}

// NewClient 创建并初始化一个 Codex client
func NewClient(serverURL string, token string) (*client, error) {
	ctx, cancel := context.WithCancel(context.Background())
	conn := newRpc(ctx)
	err := conn.Connect(serverURL, token)
	if err != nil {
		cancel()
		return nil, err
	}
	c := &client{
		serverURL: serverURL,
		authToken: token,
		conn:      conn,
		threadSub: make(map[string]clientEventHandler),
		ctx:       ctx,
		cancel:    cancel,
	}
	// 收到的请求处理
	go c.requestLoop()

	//【关键步骤】连接建立后，立刻发送 initialize 请求
	initCtx, initCancel := context.WithTimeout(ctx, 5*time.Second)
	defer initCancel()

	initParams := rpcitem.InitializeParams{}
	initParams.ClientInfo.Name = "KanFlux-Go-Client"
	initParams.ClientInfo.Version = "1.0.0"
	initParams.Capabilitie = &rpcitem.Capabilities{
		ExperimentalApi: true,
	}

	var initResult json.RawMessage
	if err = conn.Call(initCtx, rpcitem.Initialize, initParams, &initResult); err != nil {
		c.Close()
		return nil, fmt.Errorf("codex app-server initialize failed: %w", err)
	}

	return c, nil
}

func (c *client) requestLoop() {
	defer func() {
		if r := recover(); r != nil {
			go c.requestLoop()
		}
	}()
	ch := c.conn.Requests()
	for {
		select {
		case <-c.ctx.Done():
			return
		case req, ok := <-ch:
			if ok && req != nil {
				event := &clientEvent{
					ID:      req.ID,
					Method:  req.Method,
					RawData: req.Params,
				}
				switch req.Method {
				case string(rpcitem.ItemToolCall):
					event.Type = EventTypeRequest
					toolCall := rpcitem.ToolCall{}
					err := json.Unmarshal(req.Params, &toolCall)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server tool call unmarshal failed: %v", err))
						break
					}
					slog.Debug(fmt.Sprintf("toolCall: %v", toolCall))
					event.Raw = toolCall
					event.ThreadID = toolCall.ThreadID
					event.TurnID = toolCall.TurnID
				case string(rpcitem.ItemCommandExecutionRequestApproval), string(rpcitem.ExecCommandApproval),
					string(rpcitem.ItemPermissionsRequestApproval), string(rpcitem.ItemFileChangeRequestApproval):
					event.Type = EventTypeRequest
					command := rpcitem.BaseApprovalEvent{}
					err := json.Unmarshal(req.Params, &command)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server command approval unmarshal failed: %v", err))
						break
					}
					slog.Debug(fmt.Sprintf("command approval: %v", command))
					event.Raw = command
					event.ThreadID = command.ThreadID
					event.TurnID = command.TurnID
				case string(rpcitem.ItemToolRequestUserInput):
					event.Type = EventTypeRequest
					userInput := rpcitem.RequestUserInputEvent{}
					err := json.Unmarshal(req.Params, &userInput)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server user input unmarshal failed: %v", err))
						break
					}
					event.Raw = userInput
					event.ThreadID = userInput.ThreadID
					event.TurnID = userInput.TurnID
				case string(rpcitem.ItemCompleted), string(rpcitem.ItemStarted):
					event.Type = EventTypeNotification
					var itemEvt rpcitem.ItemLifecycleEvent
					err := json.Unmarshal(req.Params, &itemEvt)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server item lifecycle event unmarshal failed: %v", err))
						break
					}
					event.Raw = itemEvt
					event.ThreadID = itemEvt.ThreadID
					event.TurnID = itemEvt.TurnID
				case string(rpcitem.ItemReasoningSummaryTextDelta), string(rpcitem.ItemReasoningTextDelta), string(rpcitem.ItemAgentMessageDelta):
					event.Type = EventTypeNotification
					var itemEvt rpcitem.TextDeltaEvent
					err := json.Unmarshal(req.Params, &itemEvt)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server text delta event unmarshal failed: %v", err))
						break
					}
					if strings.HasPrefix(req.Method, "item/reasoning") {
						itemEvt.DeltaType = rpcitem.Reasoning
					} else if strings.HasPrefix(req.Method, "item/agentMessage") {
						itemEvt.DeltaType = rpcitem.AgentMessage
					}
					event.Raw = itemEvt
					event.ThreadID = itemEvt.ThreadID
					event.TurnID = itemEvt.TurnID
				case string(rpcitem.ThreadTokenUsageUpdated):
					event.Type = EventTypeNotification
					var itemEvt rpcitem.TokenUsageNotification
					err := json.Unmarshal(req.Params, &itemEvt)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server token usage event unmarshal failed: %v", err))
						break
					}
					event.Raw = itemEvt
					event.ThreadID = itemEvt.ThreadID
					event.TurnID = itemEvt.TurnID
				case string(rpcitem.TurnStart), string(rpcitem.TurnStarted), string(rpcitem.TurnCompleted):
					event.Type = EventTypeNotification
					var itemEvt rpcitem.TurnStartEvent
					err := json.Unmarshal(req.Params, &itemEvt)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server turn start event unmarshal failed: %v", err))
						break
					}
					event.Raw = itemEvt
					event.ThreadID = itemEvt.ThreadID
					event.TurnID = itemEvt.Turn.TurnID
				case string(rpcitem.NotificationMethodError):
					var itemEvt rpcitem.CodexErrorEvent
					err := json.Unmarshal(req.Params, &itemEvt)
					if err != nil {
						slog.Error(fmt.Sprintf("codex app-server code event unmarshal failed: %v", err))
						break
					}
					slog.Error("request loop handler error:" + itemEvt.Error.Message)
				default:
					slog.Debug(fmt.Sprintf("codex app-server unsupported request type: %s => %s", req.Method, req.Params.String()))
				}
				// 如果存在线程ID,并且是有效的事件，进行事件回调
				// 先走线程处理器：它会把事件映射为业务帧并标记 mapped，默认处理器据此跳过重复落库。
				if event.ThreadID != "" && event.Type != "" {
					c.threadMu.Lock()
					sub, has := c.threadSub[event.ThreadID]
					c.threadMu.Unlock()
					if has {
						callEventHandler(sub, event)
					}
				}
				if c.eHandler != nil {
					callEventHandler(c.eHandler, event)
				}
			}
		}
	}
}

// callEventHandler 隔离单个事件处理 panic：处理函数由上层注入，
// 一条坏事件不能让读循环崩溃重启（旧实现会在 recover 后另起一条循环）。
func callEventHandler(handler clientEventHandler, event *clientEvent) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("client event handler panic", "method", event.Method, "panic", r)
		}
	}()
	handler(event)
}

func (c *client) RegisterDefaultEventHandler(handler clientEventHandler) {
	c.eHandler = handler
}

// SubScribeEvent 订阅事件
func (c *client) SubScribeEvent(threadID string, handler clientEventHandler) error {
	if threadID == "" {
		return fmt.Errorf("thread id is empty")
	}
	c.threadMu.Lock()
	defer c.threadMu.Unlock()
	c.threadSub[threadID] = handler
	return nil
}

// UnSubScribeEvent 取消事件订阅
func (c *client) UnSubScribeEvent(threadID string) {
	if threadID == "" {
		return
	}
	c.threadMu.Lock()
	defer c.threadMu.Unlock()
	delete(c.threadSub, threadID)
}

// Close 关闭客户端连接
func (c *client) Close() error {
	c.cancel()
	if c.conn != nil {
		c.conn.Close()
	}
	return nil
}

// Done 返回底层连接的关闭信号（断线或 Close 后触发）。
// 连接本身不自动重连；Agent 层据此判断是否重建 client。
func (c *client) Done() <-chan struct{} {
	return c.conn.Done()
}

// Call 发送
func (c *client) Call(ctx context.Context, method rpcitem.ClientRequestMethod, params any, result any) error {
	return c.conn.Call(ctx, method, params, result)
}

// Response 底层 JSON-RPC 同步请求封装（支持 Context 超时控制）
func (c *client) Response(id any, result any) error {
	return c.conn.Response(id, result)
}

// --- 业务层 API 便捷方法 ---

func (c *client) Thread() *Thread {
	return NewThread(c)
}

// ReadThread 读取已存储 thread 的完整历史，不触发 resume。
func (c *client) ReadThread(ctx context.Context, threadID string) (*rpcitem.ThreadReadResult, error) {
	var result rpcitem.ThreadReadResult
	err := c.Call(ctx, rpcitem.ThreadRead, rpcitem.ThreadReadParams{
		ThreadID:     threadID,
		IncludeTurns: true,
	}, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// ReadTurns 批量读取指定 turn。优先走分页接口并只取 full items，旧版本或分页失败时回退 thread/read。
func (c *client) ReadTurns(ctx context.Context, threadID string, turnIDs []string) (map[string]*rpcitem.Turn, error) {
	wanted := make(map[string]struct{}, len(turnIDs))
	for _, turnID := range turnIDs {
		wanted[turnID] = struct{}{}
	}
	found := make(map[string]*rpcitem.Turn, len(turnIDs))

	var cursor string
	var listErr error
	for page := 0; page < 10; page++ {
		var result rpcitem.ThreadTurnsPage
		err := c.Call(ctx, rpcitem.ThreadTurnsList, rpcitem.ThreadTurnsListParams{
			ThreadID:      threadID,
			Limit:         50,
			SortDirection: "desc",
			ItemsView:     "full",
			Cursor:        cursor,
		}, &result)
		if err != nil {
			listErr = err
			break
		}
		for i := range result.Data {
			turnID := result.Data[i].TurnID
			if _, ok := wanted[turnID]; !ok {
				continue
			}
			if result.Data[i].ItemsView != "" && result.Data[i].ItemsView != "full" {
				continue
			}
			found[turnID] = &result.Data[i]
		}
		if len(found) == len(wanted) {
			return found, nil
		}
		if result.NextCursor == nil || *result.NextCursor == "" {
			break
		}
		cursor = *result.NextCursor
	}

	read, readErr := c.ReadThread(ctx, threadID)
	if readErr != nil {
		if listErr != nil {
			return found, fmt.Errorf("thread/turns/list: %v; thread/read: %w", listErr, readErr)
		}
		if len(found) > 0 {
			return found, nil
		}
		return nil, readErr
	}
	for i := range read.Thread.Turns {
		turnID := read.Thread.Turns[i].TurnID
		if _, ok := wanted[turnID]; !ok {
			continue
		}
		if _, ok := found[turnID]; !ok {
			found[turnID] = &read.Thread.Turns[i]
		}
	}
	if len(found) > 0 {
		return found, nil
	}
	if listErr != nil {
		return nil, fmt.Errorf("turn not found after thread/turns/list: %v", listErr)
	}
	return nil, fmt.Errorf("turns %v not found in thread %s", turnIDs, threadID)
}

// ReadTurn 读取单个 turn。
func (c *client) ReadTurn(ctx context.Context, threadID, turnID string) (*rpcitem.Turn, error) {
	turns, err := c.ReadTurns(ctx, threadID, []string{turnID})
	if err != nil {
		return nil, err
	}
	turn := turns[turnID]
	if turn == nil {
		return nil, fmt.Errorf("turn %s not found in thread %s", turnID, threadID)
	}
	return turn, nil
}
