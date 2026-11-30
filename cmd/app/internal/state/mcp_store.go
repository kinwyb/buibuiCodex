package state

import (
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// KeyValueDraft 是可增删的键值配置项。
type KeyValueDraft struct {
	Key   string
	Value string
}

// MCPDraft 是 MCP Inspector 中的配置。
type MCPDraft struct {
	OriginalName   string
	New            bool
	Name           string
	Mode           string
	Enabled        bool
	Command        string
	Args           string
	URL            string
	Env            []KeyValueDraft
	Headers        []KeyValueDraft
	Auth           string
	AuthConfigured bool
	ClearAuth      bool
	Note           string
}

// MCPItem 是 MCP 列表中的一项。
type MCPItem struct {
	Config         api.MCPServer
	AuthConfigured bool
}

// MCPPage 是 MCP 模块列表、编辑器和发布状态。
type MCPPage struct {
	Loaded            bool
	Loading           bool
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	Items             []MCPItem
	ConfiguredSecrets map[string]bool
	Selected          string
	Draft             MCPDraft
	CandidateRevision uint64
	Dirty             bool
	Busy              bool
	Err               string
	FieldErrors       []api.ErrorField
	Notice            string
}

func (s *Store) MCPLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mcp.Loaded
}

func (s *Store) BeginMCPLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcp.Loading || s.mcp.Busy {
		return false
	}
	s.mcp.Loading = true
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil
	return true
}

func (s *Store) FinishMCP(snapshot api.MCPSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcp.Loading = false
	if err != nil {
		s.mcp.Err = err.Error()
		return
	}
	s.mcp.Loaded = true
	s.mcp.ActiveRevision = snapshot.ActiveRevision
	s.mcp.RunningRevision = snapshot.RunningRevision
	s.mcp.WorkingRevision = snapshot.WorkingRevision
	s.mcp.PendingRestart = snapshot.PendingRestart
	s.mcp.ConfiguredSecrets = secretSet(snapshot.ConfiguredSecrets)
	s.mcp.Items = mcpItems(snapshot.Value, s.mcp.ConfiguredSecrets)
	s.mcp.CandidateRevision = candidateRevision(snapshot.ActiveRevision, snapshot.WorkingRevision)
	s.mcp.Dirty = false
	s.mcp.Busy = false
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil

	selected := s.mcp.Selected
	if findMCPItem(s.mcp.Items, selected) == nil && len(s.mcp.Items) > 0 {
		selected = s.mcp.Items[0].Config.Name
	}
	s.selectMCPLocked(selected)
}

func (s *Store) SelectMCP(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if findMCPItem(s.mcp.Items, name) == nil {
		return
	}
	s.selectMCPLocked(name)
}

func (s *Store) DiscardMCPDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := s.mcp.Draft.OriginalName
	if findMCPItem(s.mcp.Items, name) == nil && len(s.mcp.Items) > 0 {
		name = s.mcp.Items[0].Config.Name
	}
	s.selectMCPLocked(name)
}

func (s *Store) selectMCPLocked(name string) {
	s.mcp.Selected = name
	item := findMCPItem(s.mcp.Items, name)
	if item == nil {
		s.mcp.Draft = MCPDraft{}
		return
	}
	s.mcp.Draft = mcpDraftFromItem(*item)
	s.mcp.Dirty = false
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil
	s.mcp.Notice = ""
}

func (s *Store) NewMCP() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcp.Selected = ""
	s.mcp.Draft = MCPDraft{
		New:     true,
		Mode:    "stdio",
		Enabled: true,
	}
	s.mcp.Dirty = true
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil
	s.mcp.Notice = ""
}

func (s *Store) UpdateMCPDraft(draft MCPDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcp.Draft = cloneMCPDraft(draft)
	if draft.New {
		s.mcp.Dirty = true
		return
	}
	item := findMCPItem(s.mcp.Items, draft.OriginalName)
	if item == nil {
		s.mcp.Dirty = true
		return
	}
	s.mcp.Dirty = !sameMCPDraft(draft, item.Config)
}

func (s *Store) BeginMCPAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcp.Busy || s.mcp.Loading {
		return false
	}
	s.mcp.Busy = true
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil
	s.mcp.Notice = ""
	return true
}

func (s *Store) FinishMCPSave(
	result api.ModuleSaveResult,
	value api.MCPValue,
	draft MCPDraft,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updateMCPConfiguredLocked(value, draft)
	s.mcp.ActiveRevision = result.ActiveRevision
	s.mcp.RunningRevision = result.RunningRevision
	s.mcp.WorkingRevision = result.Revision
	s.mcp.PendingRestart = result.PendingRestart
	s.mcp.Items = mcpItems(value, s.mcp.ConfiguredSecrets)
	s.mcp.CandidateRevision = result.Revision
	s.mcp.Selected = draft.Name
	if item := findMCPItem(s.mcp.Items, draft.Name); item != nil {
		s.mcp.Draft = mcpDraftFromItem(*item)
	}
	s.mcp.Dirty = false
	s.mcp.Busy = false
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil
	s.mcp.Notice = "已生成候选版本 v" + strconv.FormatUint(result.Revision, 10)
}

func (s *Store) FinishMCPDelete(result api.ModuleSaveResult, value api.MCPValue, deleted string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeMCPConfiguredLocked(deleted)
	s.mcp.ActiveRevision = result.ActiveRevision
	s.mcp.RunningRevision = result.RunningRevision
	s.mcp.WorkingRevision = result.Revision
	s.mcp.PendingRestart = result.PendingRestart
	s.mcp.Items = mcpItems(value, s.mcp.ConfiguredSecrets)
	s.mcp.CandidateRevision = result.Revision
	s.mcp.Selected = ""
	if len(s.mcp.Items) > 0 {
		s.mcp.Selected = s.mcp.Items[0].Config.Name
	}
	s.selectMCPLocked(s.mcp.Selected)
	s.mcp.CandidateRevision = result.Revision
	s.mcp.Busy = false
	s.mcp.Notice = "已删除 " + deleted + "，生成候选版本 v" + strconv.FormatUint(result.Revision, 10)
}

func (s *Store) FinishMCPActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateModuleViewsExceptLocked(
		PageMCP,
		result.ActiveRevision,
		result.RunningRevision,
		result.PendingRestart,
	)
	s.mcp.ActiveRevision = result.ActiveRevision
	s.mcp.RunningRevision = result.RunningRevision
	s.mcp.WorkingRevision = result.ActiveRevision
	s.mcp.PendingRestart = result.PendingRestart
	s.mcp.CandidateRevision = 0
	s.mcp.Dirty = false
	s.mcp.Busy = false
	s.mcp.Err = ""
	s.mcp.FieldErrors = nil
	if result.PendingRestart {
		s.mcp.Notice = "配置已激活，等待业务服务重启"
	} else {
		s.mcp.Notice = "配置已激活"
	}
}

func (s *Store) FailMCPAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcp.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.mcp.Err = apiErr.Error()
		s.mcp.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.mcp.Err = err.Error()
	s.mcp.FieldErrors = nil
}

func (s *Store) updateMCPConfiguredLocked(value api.MCPValue, draft MCPDraft) {
	for _, server := range value.MCP {
		if server.Name != draft.Name {
			continue
		}
		previous := cloneBoolMap(s.mcp.ConfiguredSecrets)
		authPath := SecretPath("mcp", server.Name, "auth")
		authWasConfigured := previous[authPath]
		s.removeMCPConfiguredLocked(server.Name)
		if draft.Auth != "" || (!draft.ClearAuth && authWasConfigured) {
			s.mcp.ConfiguredSecrets[authPath] = true
		}
		for key := range server.Env {
			path := SecretPath("mcp", server.Name, "env", key)
			if previous[path] || draftValue(draft.Env, key) != "" {
				s.mcp.ConfiguredSecrets[path] = true
			}
		}
		for key := range server.Headers {
			path := SecretPath("mcp", server.Name, "http_headers", key)
			if previous[path] || draftValue(draft.Headers, key) != "" {
				s.mcp.ConfiguredSecrets[path] = true
			}
		}
	}
}

func (s *Store) removeMCPConfiguredLocked(name string) {
	prefix := SecretPath("mcp", name) + "."
	for path := range s.mcp.ConfiguredSecrets {
		if strings.HasPrefix(path, prefix) {
			delete(s.mcp.ConfiguredSecrets, path)
		}
	}
}

func draftValue(values []KeyValueDraft, key string) string {
	for _, value := range values {
		if value.Key == key {
			return value.Value
		}
	}
	return ""
}

func mcpItems(value api.MCPValue, configured map[string]bool) []MCPItem {
	items := make([]MCPItem, len(value.MCP))
	for i, server := range value.MCP {
		items[i] = MCPItem{
			Config:         cloneMCPServer(server),
			AuthConfigured: configured[SecretPath("mcp", server.Name, "auth")],
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Config.Name < items[j].Config.Name
	})
	return items
}

func mcpDraftFromItem(item MCPItem) MCPDraft {
	mode := "stdio"
	if item.Config.URL != "" {
		mode = "http"
	}
	return MCPDraft{
		OriginalName:   item.Config.Name,
		Name:           item.Config.Name,
		Mode:           mode,
		Enabled:        item.Config.Enabled,
		Command:        item.Config.Command,
		Args:           strings.Join(item.Config.Args, "\n"),
		URL:            item.Config.URL,
		Env:            keyValueDrafts(item.Config.Env),
		Headers:        keyValueDrafts(item.Config.Headers),
		AuthConfigured: item.AuthConfigured,
	}
}

func keyValueDrafts(values map[string]string) []KeyValueDraft {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]KeyValueDraft, 0, len(keys))
	for _, key := range keys {
		result = append(result, KeyValueDraft{Key: key})
	}
	return result
}

func findMCPItem(items []MCPItem, name string) *MCPItem {
	for i := range items {
		if items[i].Config.Name == name {
			return &items[i]
		}
	}
	return nil
}

func sameMCPDraft(draft MCPDraft, server api.MCPServer) bool {
	if draft.Name != server.Name ||
		draft.Enabled != server.Enabled ||
		draft.Auth != "" ||
		draft.ClearAuth {
		return false
	}
	if draft.Mode == "http" {
		return draft.URL == server.URL &&
			draft.Command == "" &&
			draft.Args == "" &&
			len(draft.Env) == 0 &&
			sameKVKeys(draft.Headers, server.Headers)
	}
	return draft.Command == server.Command &&
		draft.Args == strings.Join(server.Args, "\n") &&
		draft.URL == "" &&
		len(draft.Headers) == 0 &&
		sameKVKeys(draft.Env, server.Env)
}

func sameKVKeys(drafts []KeyValueDraft, values map[string]string) bool {
	if len(drafts) != len(values) {
		return false
	}
	for _, draft := range drafts {
		if _, ok := values[draft.Key]; !ok || draft.Key == "" || draft.Value != "" {
			return false
		}
	}
	return true
}

func cloneMCPPage(page MCPPage) MCPPage {
	items := make([]MCPItem, len(page.Items))
	for i, item := range page.Items {
		items[i] = MCPItem{Config: cloneMCPServer(item.Config), AuthConfigured: item.AuthConfigured}
	}
	page.Items = items
	page.ConfiguredSecrets = cloneBoolMap(page.ConfiguredSecrets)
	page.Draft = cloneMCPDraft(page.Draft)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}

func cloneMCPDraft(draft MCPDraft) MCPDraft {
	draft.Env = append([]KeyValueDraft(nil), draft.Env...)
	draft.Headers = append([]KeyValueDraft(nil), draft.Headers...)
	return draft
}

func cloneMCPServer(server api.MCPServer) api.MCPServer {
	server.Args = append([]string(nil), server.Args...)
	if server.Env != nil {
		server.Env = cloneStringMap(server.Env)
	}
	if server.Headers != nil {
		server.Headers = cloneStringMap(server.Headers)
	}
	return server
}

func cloneStringMap(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}
