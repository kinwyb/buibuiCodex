package driver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// CodexConfig 本机 codex 驱动配置。
type CodexConfig struct {
	ProfileID    string
	Model        string
	CodexBin     string
	ListenAddr   string
	ConfigPath   string
	WorkDir      string
	Description  string
	Env          map[string]string
	ProviderName string
	APIBaseURL   string
	APIKey       string
	// ExtraSkillRoots 额外技能根目录（随本机 app 分发的内置技能）
	ExtraSkillRoots []string
	// UploadFile 可选：注册本地 send_file 工具，把本机文件上传给用户
	UploadFile UploadFunc
}

// codexRunner 抽象 codex.Agent 的能力，便于测试替换。
type codexRunner interface {
	Init() error
	Skills(ctx context.Context) ([]messages.Skill, error)
	Prompt(ctx context.Context, state *common.AgentMessage) error
	Steer(ctx context.Context, state *common.AgentMessage) error
	Cancel(ctx context.Context, sessionID string) error
	Approve(approvalID any, approve messages.ApprovalDecision) error
	AnswerUserInput(requestID any, answers map[string][]string) error
	Close() error
	RegisterTool(namespace, desc string, ts ...tools.Tool)
	RegisterToolGroup(group *tools.ToolGroup)
}

type codexTurn struct {
	sessionID string
	state     *common.AgentMessage
	emit      Emit
}

// Codex 本机 codex 执行驱动：复用 internal/agents/codex 的事件翻译与客户端，
// 进程改为本机 app-server（不走 Docker）。
type Codex struct {
	cfg CodexConfig

	mu      sync.Mutex
	agent   codexRunner
	started bool
	turns   map[string]*codexTurn // reqID -> 运行中的一轮

	// newAgent 测试可替换；生产走 codex.NewLocalAgent
	newAgent func(CodexConfig) codexRunner
}

// NewCodex 创建 codex 驱动。
func NewCodex(cfg CodexConfig) *Codex {
	if strings.TrimSpace(cfg.CodexBin) == "" {
		cfg.CodexBin = "codex"
	}
	return &Codex{
		cfg:   cfg,
		turns: make(map[string]*codexTurn),
		newAgent: func(cfg CodexConfig) codexRunner {
			return codex.NewLocalAgent(codex.LocalConfig{
				Name:            cfg.ProfileID,
				BinPath:         cfg.CodexBin,
				ListenAddr:      cfg.ListenAddr,
				ConfigPath:      cfg.ConfigPath,
				Env:             cfg.Env,
				WorkDir:         cfg.WorkDir,
				Model:           cfg.Model,
				Description:     cfg.Description,
				ProviderName:    cfg.ProviderName,
				APIBaseURL:      cfg.APIBaseURL,
				APIKey:          cfg.APIKey,
				ExtraSkillRoots: cfg.ExtraSkillRoots,
			})
		},
	}
}

// Capabilities 本机 codex 支持的能力。
func (d *Codex) Capabilities() []string {
	return CapabilitiesFor("codex")
}

// Start 启动本机 codex app-server 并注册内置工具。
func (d *Codex) Start(ctx context.Context) error {
	d.mu.Lock()
	if d.started && d.agent != nil {
		d.mu.Unlock()
		return nil
	}
	agent := d.newAgent(d.cfg)
	d.mu.Unlock()

	if err := agent.Init(); err != nil {
		return err
	}
	if d.cfg.UploadFile != nil {
		agent.RegisterTool("base", "本机基础操作", d.sendFileTool())
	}

	d.mu.Lock()
	d.agent = agent
	d.started = true
	d.mu.Unlock()
	return nil
}

// Skills 返回本机 codex 实际加载的技能。
func (d *Codex) Skills(ctx context.Context) ([]messages.Skill, error) {
	agent := d.currentAgent()
	if agent == nil {
		return nil, errors.New("codex driver not started")
	}
	return agent.Skills(ctx)
}

// SetServerTools 把服务端下发的动态工具（ui_observe / ui_act / ui_navigate）注册为本地动态工具。
func (d *Codex) SetServerTools(defs []protocol.ToolDefinition, invoker ToolInvoker) {
	agent := d.currentAgent()
	if agent == nil || invoker == nil || len(defs) == 0 {
		return
	}
	grouped := make(map[string][]tools.Tool)
	groupDesc := make(map[string]string)
	order := make([]string, 0, len(defs))
	for _, def := range defs {
		def := def
		ns := strings.TrimSpace(def.Namespace)
		if ns == "" {
			ns = "remote"
		}
		if _, ok := grouped[ns]; !ok {
			order = append(order, ns)
			groupDesc[ns] = strings.TrimSpace(def.NamespaceDesc)
		}
		grouped[ns] = append(grouped[ns], tools.NewBaseToolWithState(def.Name, def.Description, def.Input,
			func(ctx context.Context, state *common.AgentMessage, args map[string]any) (string, error) {
				if state == nil {
					return "", errors.New("缺少本轮上下文，无法调用服务端工具")
				}
				return invoker.CallTool(ctx, state.ReqID, def.Name, args)
			}))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ns := range order {
		agent.RegisterTool(ns, groupDesc[ns], grouped[ns]...)
	}
}

// StartTurn 在本机 codex 上执行一轮对话。
func (d *Codex) StartTurn(ctx context.Context, req TurnRequest, emit Emit) error {
	agent := d.currentAgent()
	if agent == nil {
		return errors.New("codex driver not started")
	}
	if req.Metadata == nil {
		req.Metadata = messages.NewMetaData()
	}
	if strings.TrimSpace(req.ThreadID) != "" {
		req.Metadata.SetThreadID(req.ThreadID)
	}
	input := &messages.InputMessage{
		ID: req.ReqID,
		Sender: &messages.Sender{
			Session:   req.SessionID,
			Channel:   "local",
			AccountID: req.UserID,
			SenderID:  req.UserID,
			ChatID:    req.SessionID,
		},
		Content:  req.Content,
		Media:    req.Media,
		Skills:   req.Skills,
		Metadata: req.Metadata,
	}
	state := common.NewAgentMessage(input)
	turn := &codexTurn{sessionID: req.SessionID, state: state, emit: emit}
	state.EventHandler = func(ev *messages.Event) {
		stampTurnMetadata(ev, state)
		if emit != nil {
			emit(ev)
		}
	}

	d.mu.Lock()
	d.turns[req.ReqID] = turn
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.turns, req.ReqID)
		d.mu.Unlock()
	}()

	return agent.Prompt(ctx, state)
}

// Steer 向运行中的一轮追加输入。
func (d *Codex) Steer(ctx context.Context, reqID, content string) error {
	agent := d.currentAgent()
	turn := d.turnByReq(reqID)
	if agent == nil || turn == nil {
		return fmt.Errorf("no running turn for request %s", reqID)
	}
	state := common.NewAgentMessage(&messages.InputMessage{
		ID:      "steer-" + reqID,
		Sender:  &messages.Sender{Session: turn.sessionID, Channel: "local", AccountID: d.cfg.ProfileID, SenderID: d.cfg.ProfileID, ChatID: turn.sessionID},
		Content: content,
	})
	return agent.Steer(ctx, state)
}

// Cancel 取消运行中的一轮。
func (d *Codex) Cancel(ctx context.Context, reqID string) error {
	agent := d.currentAgent()
	turn := d.turnByReq(reqID)
	if agent == nil || turn == nil {
		return nil
	}
	return agent.Cancel(ctx, turn.sessionID)
}

// Approve 回传审批决定。
func (d *Codex) Approve(approvalID any, decision messages.ApprovalDecision) error {
	agent := d.currentAgent()
	if agent == nil {
		return errors.New("codex driver not started")
	}
	return agent.Approve(approvalID, decision)
}

// AnswerUserInput 回传结构化提问作答。
func (d *Codex) AnswerUserInput(requestID any, answers map[string][]string) error {
	agent := d.currentAgent()
	if agent == nil {
		return errors.New("codex driver not started")
	}
	return agent.AnswerUserInput(requestID, answers)
}

// Close 停止本机 codex 进程。
func (d *Codex) Close() error {
	d.mu.Lock()
	agent := d.agent
	d.agent = nil
	d.started = false
	d.mu.Unlock()
	if agent == nil {
		return nil
	}
	return agent.Close()
}

func (d *Codex) currentAgent() codexRunner {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.agent
}

func (d *Codex) turnByReq(reqID string) *codexTurn {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.turns[reqID]
}

func (d *Codex) emitForReq(reqID string) Emit {
	turn := d.turnByReq(reqID)
	if turn == nil {
		return nil
	}
	return turn.emit
}

// stampTurnMetadata 保证事件带齐 thread_id / turn_id / root_turn_id。
// codex 事件通常已带上；这里兜底同步本轮输入元数据，服务端据此绑定 thread 与 turn。
func stampTurnMetadata(ev *messages.Event, state *common.AgentMessage) {
	if ev == nil {
		return
	}
	if ev.Metadata == nil {
		ev.Metadata = messages.NewMetaData()
	}
	if state == nil || state.Input == nil || state.Input.Metadata == nil {
		return
	}
	for _, key := range []string{messages.MetaDataThreadID, messages.MetaDataTurnID, messages.MetaDataRootTurnID} {
		if ev.Metadata.GetString(key) == "" {
			if value := state.Input.Metadata.GetString(key); value != "" {
				ev.Metadata.SetValue(key, value)
			}
		}
	}
}

// sendFileTool 注册本地 send_file：上传本机文件到服务端，并补一节带附件的 tool_completed 事件。
func (d *Codex) sendFileTool() tools.Tool {
	params := common.ToolInput{
		Type: "object",
		Properties: map[string]common.ToolProperties{
			"path":    {Type: "string", Description: "本机文件路径"},
			"caption": {Type: "string", Description: "文件说明（可选）"},
		},
		Required: []string{"path"},
	}
	return tools.NewBaseToolWithState("send_file", "把本机文件发送给用户：上传到服务端后由界面展示下载卡片", params,
		func(ctx context.Context, state *common.AgentMessage, args map[string]any) (string, error) {
			path := strings.TrimSpace(fmt.Sprint(args["path"]))
			if path == "" || path == "<nil>" {
				return "", errors.New("path 不能为空")
			}
			file, err := os.Open(path)
			if err != nil {
				return "", fmt.Errorf("打开文件失败: %w", err)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil {
				return "", fmt.Errorf("读取文件信息失败: %w", err)
			}
			if info.IsDir() {
				return "", fmt.Errorf("不能发送目录: %s", path)
			}
			caption, _ := args["caption"].(string)
			uploaded, err := d.cfg.UploadFile(ctx, filepath.Base(path), file)
			if err != nil {
				return "", err
			}
			if state != nil {
				if emit := d.emitForReq(state.ReqID); emit != nil {
					emit(sendFileEvent(uploaded, caption))
				}
			}
			return "文件已发送: " + uploaded.Name, nil
		})
}

// sendFileEvent 构造带附件卡片的 tool_completed 事件（与服务端 send_file 的推送格式一致）。
func sendFileEvent(uploaded *api.UploadedFile, caption string) *messages.Event {
	if uploaded == nil {
		return nil
	}
	meta := messages.NewMediaMetaData()
	meta.SetFileName(uploaded.Name)
	meta.SetValue("fileID", uploaded.ID)
	meta.SetValue("size", uploaded.Size)
	if caption != "" {
		meta.SetValue("caption", caption)
	}
	return &messages.Event{
		EventID: "send_file_" + uploaded.ID,
		Type:    messages.EventToolCompleted,
		Message: &messages.Message{
			Role:    messages.RoleTool,
			Content: caption,
			Media: []messages.Media{{
				Type:     mediaTypeByName(uploaded.Name),
				URL:      uploaded.URL,
				MimeType: uploaded.Mime,
				Metadata: meta,
			}},
			ToolCalls: []messages.ToolCall{{
				ID:     "send_file_" + uploaded.ID,
				Type:   messages.ToolTypeFunction,
				Name:   "send_file",
				Result: "文件已发送: " + uploaded.Name,
			}},
		},
	}
}

func mediaTypeByName(name string) messages.MediaType {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg", ".ico", ".heic":
		return messages.MediaTypeImage
	case ".mp3", ".wav", ".m4a", ".aac", ".ogg", ".flac", ".amr", ".silk":
		return messages.MediaTypeAudio
	default:
		return messages.MediaTypeFile
	}
}
