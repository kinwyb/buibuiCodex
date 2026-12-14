package state

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

type Page string

const (
	PageOverview  Page = "overview"
	PageAgents    Page = "agents"
	PageProviders Page = "providers"
	PageMCP       Page = "mcp"
	PageMappings  Page = "mappings"
	PageChannels  Page = "channels"
	PageTasks     Page = "tasks"
	PageRuntime   Page = "runtime"
	PageHistory   Page = "history"
)

// Snapshot 是 view 一次构建看到的状态副本。
type Snapshot struct {
	Page      Page
	Overview  api.Overview
	Agents    AgentPage
	Providers ProviderPage
	MCP       MCPPage
	Mappings  MappingPage
	Channels  ChannelPage
	Tasks     TaskPage
	Runtime   RuntimePage
	History   HistoryPage
	Loading   bool
	Err       string
}

// AgentDraft 是 Inspector 中正在编辑的 Agent 配置。
type AgentDraft struct {
	OriginalName string
	New          bool
	Name         string
	Description  string
	Provider     string
	Model        string
	MCP          []string
	UseAllMCP    bool
	DockerImage  string
	EnableMemory bool
	IsDefault    bool
	Note         string
}

// AgentPage 是 Agent 模块列表、编辑器和发布状态。
type AgentPage struct {
	Loaded            bool
	Loading           bool
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	DefaultAgent      string
	Agents            []api.Agent
	ProviderOptions   []string
	MCPOptions        []string
	Selected          string
	Draft             AgentDraft
	CandidateRevision uint64
	Dirty             bool
	Busy              bool
	Err               string
	FieldErrors       []api.ErrorField
	Notice            string
}

// Store 保存原生界面状态，并允许 REST goroutine 安全地提交结果。
type Store struct {
	mu        sync.Mutex
	page      Page
	overview  api.Overview
	agents    AgentPage
	providers ProviderPage
	mcp       MCPPage
	mappings  MappingPage
	channels  ChannelPage
	tasks     TaskPage
	runtime   RuntimePage
	history   HistoryPage
	loading   bool
	err       string
}

func New() *Store {
	return &Store{page: PageOverview}
}

func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{
		Page:      s.page,
		Overview:  s.overview,
		Agents:    cloneAgentPage(s.agents),
		Providers: cloneProviderPage(s.providers),
		MCP:       cloneMCPPage(s.mcp),
		Mappings:  cloneMappingPage(s.mappings),
		Channels:  cloneChannelPage(s.channels),
		Tasks:     cloneTaskPage(s.tasks),
		Runtime:   cloneRuntimePage(s.runtime),
		History:   cloneHistoryPage(s.history),
		Loading:   s.loading,
		Err:       s.err,
	}
}

func (s *Store) SetPage(page Page) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.page = page
}

// AgentsLoaded 报告 Agent 模块是否已成功读取。
func (s *Store) AgentsLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agents.Loaded
}

// BeginAgentsLoad 标记 Agent 模块开始读取。
func (s *Store) BeginAgentsLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agents.Loading || s.agents.Busy {
		return false
	}
	s.agents.Loading = true
	s.agents.Err = ""
	s.agents.FieldErrors = nil
	return true
}

// FinishAgents 提交 Agent 模块读取结果。
func (s *Store) FinishAgents(snapshot api.AgentsSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents.Loading = false
	if err != nil {
		s.agents.Err = err.Error()
		return
	}
	s.agents.Loaded = true
	s.agents.ActiveRevision = snapshot.ActiveRevision
	s.agents.RunningRevision = snapshot.RunningRevision
	s.agents.WorkingRevision = snapshot.WorkingRevision
	s.agents.PendingRestart = snapshot.PendingRestart
	s.agents.DefaultAgent = snapshot.Value.Agent
	s.agents.Agents = cloneAgents(snapshot.Value.Agents)
	s.agents.ProviderOptions = append([]string(nil), snapshot.Providers...)
	s.agents.MCPOptions = append([]string(nil), snapshot.MCP...)
	s.agents.CandidateRevision = candidateRevision(snapshot.ActiveRevision, snapshot.WorkingRevision)
	s.agents.Dirty = false
	s.agents.Busy = false
	s.agents.Err = ""
	s.agents.FieldErrors = nil

	selected := s.agents.Selected
	if findAgent(s.agents.Agents, selected) == nil {
		selected = s.agents.DefaultAgent
		if findAgent(s.agents.Agents, selected) == nil && len(s.agents.Agents) > 0 {
			selected = s.agents.Agents[0].Name
		}
	}
	s.selectAgentLocked(selected)
}

// SelectAgent 选择列表中的 Agent 并重置 Inspector。
func (s *Store) SelectAgent(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if findAgent(s.agents.Agents, name) == nil {
		return
	}
	s.selectAgentLocked(name)
}

// DiscardAgentDraft 丢弃当前未保存修改并恢复已保存内容。
func (s *Store) DiscardAgentDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := s.agents.Draft.OriginalName
	if findAgent(s.agents.Agents, name) == nil {
		name = s.agents.DefaultAgent
		if findAgent(s.agents.Agents, name) == nil && len(s.agents.Agents) > 0 {
			name = s.agents.Agents[0].Name
		}
	}
	s.selectAgentLocked(name)
}

func (s *Store) selectAgentLocked(name string) {
	s.agents.Selected = name
	agent := findAgent(s.agents.Agents, name)
	if agent == nil {
		s.agents.Draft = AgentDraft{}
		return
	}
	s.agents.Draft = draftFromAgent(*agent, s.agents.DefaultAgent == name)
	s.agents.Draft.Note = ""
	s.agents.Dirty = false
	s.agents.Err = ""
	s.agents.FieldErrors = nil
	s.agents.Notice = ""
}

// NewAgent 在 Inspector 中创建空白 Agent 草稿。
func (s *Store) NewAgent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents.Selected = ""
	s.agents.Draft = AgentDraft{
		New:          true,
		EnableMemory: true,
		UseAllMCP:    true,
	}
	s.agents.Dirty = true
	s.agents.Err = ""
	s.agents.FieldErrors = nil
	s.agents.Notice = ""
}

// UpdateAgentDraft 保存 Inspector 当前输入，并重新计算未保存状态。
func (s *Store) UpdateAgentDraft(draft AgentDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents.Draft = cloneAgentDraft(draft)
	if draft.New {
		s.agents.Dirty = true
		return
	}
	original := findAgent(s.agents.Agents, draft.OriginalName)
	s.agents.Dirty = original == nil ||
		!sameAgent(draft, *original) ||
		draft.IsDefault != (s.agents.DefaultAgent == draft.OriginalName)
}

// BeginAgentAction 标记保存或激活开始。
func (s *Store) BeginAgentAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agents.Busy || s.agents.Loading {
		return false
	}
	s.agents.Busy = true
	s.agents.Err = ""
	s.agents.FieldErrors = nil
	s.agents.Notice = ""
	return true
}

// FinishAgentSave 记录候选 revision 和保存后的模块内容。
func (s *Store) FinishAgentSave(result api.ModuleSaveResult, value api.AgentsValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents.ActiveRevision = result.ActiveRevision
	s.agents.RunningRevision = result.RunningRevision
	s.agents.WorkingRevision = result.Revision
	s.agents.PendingRestart = result.PendingRestart
	s.agents.DefaultAgent = value.Agent
	s.agents.Agents = cloneAgents(value.Agents)
	s.agents.CandidateRevision = result.Revision
	s.agents.Selected = s.agents.Draft.Name
	s.agents.Draft.OriginalName = s.agents.Draft.Name
	s.agents.Draft.New = false
	s.agents.Draft.Note = ""
	s.agents.Dirty = false
	s.agents.Busy = false
	s.agents.Err = ""
	s.agents.FieldErrors = nil
	s.agents.Notice = "已生成候选版本 v" + strconv.FormatUint(result.Revision, 10)
}

// FinishAgentActivate 记录激活结果和待重启状态。
func (s *Store) FinishAgentActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateModuleViewsExceptLocked(
		PageAgents,
		result.ActiveRevision,
		result.RunningRevision,
		result.PendingRestart,
	)
	s.agents.ActiveRevision = result.ActiveRevision
	s.agents.RunningRevision = result.RunningRevision
	s.agents.WorkingRevision = result.ActiveRevision
	s.agents.PendingRestart = result.PendingRestart
	s.agents.CandidateRevision = 0
	s.agents.Dirty = false
	s.agents.Busy = false
	s.agents.Err = ""
	s.agents.FieldErrors = nil
	s.agents.Notice = activationNotice(result)
}

// FailAgentAction 记录保存或激活失败，并保留结构化字段错误。
func (s *Store) FailAgentAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.agents.Err = apiErr.Error()
		s.agents.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.agents.Err = err.Error()
	s.agents.FieldErrors = nil
}

// BeginLoad 标记一次加载开始；已有加载在途时返回 false。
func (s *Store) BeginLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loading {
		return false
	}
	s.loading = true
	s.err = ""
	return true
}

func (s *Store) Finish(overview api.Overview, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overview = overview
	s.loading = false
	if err != nil {
		s.err = err.Error()
	} else {
		s.err = ""
	}
}

func cloneAgentPage(page AgentPage) AgentPage {
	page.Agents = cloneAgents(page.Agents)
	page.ProviderOptions = append([]string(nil), page.ProviderOptions...)
	page.MCPOptions = append([]string(nil), page.MCPOptions...)
	page.Draft = cloneAgentDraft(page.Draft)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}

func candidateRevision(active, working uint64) uint64 {
	if working != 0 && working != active {
		return working
	}
	return 0
}

func (s *Store) invalidateModuleViewsExceptLocked(
	keep Page,
	active, running uint64,
	pending bool,
) {
	if s.overview.RuntimeLoaded {
		s.overview.ActiveRevision = active
		s.overview.RunningRevision = running
		s.overview.PendingRestart = pending
	}
	if keep != PageAgents {
		s.agents = AgentPage{}
	}
	if keep != PageProviders {
		s.providers = ProviderPage{}
	}
	if keep != PageMCP {
		s.mcp = MCPPage{}
	}
	if keep != PageMappings {
		s.mappings = MappingPage{}
	}
	if keep != PageChannels {
		s.channels = ChannelPage{}
	}
	if keep != PageRuntime {
		s.runtime = RuntimePage{}
	}
}

func cloneChannelPage(page ChannelPage) ChannelPage {
	page.Value = cloneChannelsValue(page.Value)
	page.Draft = cloneChannelsDraft(page.Draft)
	page.AgentOptions = append([]string(nil), page.AgentOptions...)
	page.ChannelOptions = append([]string(nil), page.ChannelOptions...)
	page.ConfiguredSecrets = cloneBoolMap(page.ConfiguredSecrets)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}

func cloneAgents(agents []api.Agent) []api.Agent {
	result := make([]api.Agent, len(agents))
	for i, agent := range agents {
		result[i] = agent
		result[i].MCP = append([]string(nil), agent.MCP...)
		if agent.MCPProvider != nil {
			result[i].MCPProvider = make(map[string]json.RawMessage, len(agent.MCPProvider))
			for name, value := range agent.MCPProvider {
				result[i].MCPProvider[name] = append(json.RawMessage(nil), value...)
			}
		}
	}
	return result
}

func cloneAgentDraft(draft AgentDraft) AgentDraft {
	draft.MCP = append([]string(nil), draft.MCP...)
	return draft
}

func draftFromAgent(agent api.Agent, isDefault bool) AgentDraft {
	return AgentDraft{
		OriginalName: agent.Name,
		Name:         agent.Name,
		Description:  agent.Description,
		Provider:     agent.Provider,
		Model:        agent.Model,
		MCP:          append([]string(nil), agent.MCP...),
		UseAllMCP:    len(agent.MCP) == 0,
		DockerImage:  agent.DockerImage,
		EnableMemory: agent.EnableMemory,
		IsDefault:    isDefault,
	}
}

func findAgent(agents []api.Agent, name string) *api.Agent {
	for i := range agents {
		if agents[i].Name == name {
			return &agents[i]
		}
	}
	return nil
}

func sameAgent(draft AgentDraft, agent api.Agent) bool {
	return draft.Name == agent.Name &&
		draft.Description == agent.Description &&
		draft.Provider == agent.Provider &&
		draft.Model == agent.Model &&
		draft.DockerImage == agent.DockerImage &&
		draft.EnableMemory == agent.EnableMemory &&
		sameStrings(draft.MCP, agent.MCP)
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := append([]string(nil), a...)
	right := append([]string(nil), b...)
	sort.Strings(left)
	sort.Strings(right)
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
