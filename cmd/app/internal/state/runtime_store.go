package state

import (
	"errors"
	"reflect"
	"strconv"
	"strings"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// RuntimeDraft 是运行参数模块尚未保存的完整内容。
type RuntimeDraft struct {
	Value        api.RuntimeValue
	ClearSecrets map[string]bool
	Note         string
}

// RuntimePage 是运行参数模块的分组表单和发布状态。
type RuntimePage struct {
	Loaded            bool
	Loading           bool
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	Value             api.RuntimeValue
	Draft             RuntimeDraft
	ConfiguredSecrets map[string]bool
	CandidateRevision uint64
	Dirty             bool
	Busy              bool
	Err               string
	FieldErrors       []api.ErrorField
	Notice            string
}

func (s *Store) RuntimeLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtime.Loaded
}

func (s *Store) BeginRuntimeLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtime.Loading || s.runtime.Busy {
		return false
	}
	s.runtime.Loading = true
	s.runtime.Err = ""
	s.runtime.FieldErrors = nil
	return true
}

func (s *Store) FinishRuntime(snapshot api.RuntimeSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime.Loading = false
	if err != nil {
		s.runtime.Err = err.Error()
		return
	}
	value := sanitizeRuntimeValue(normalizeRuntimeValue(snapshot.Value))
	s.runtime.Loaded = true
	s.runtime.ActiveRevision = snapshot.ActiveRevision
	s.runtime.RunningRevision = snapshot.RunningRevision
	s.runtime.WorkingRevision = snapshot.WorkingRevision
	s.runtime.PendingRestart = snapshot.PendingRestart
	s.runtime.Value = value
	s.runtime.Draft = RuntimeDraft{
		Value:        cloneRuntimeValue(value),
		ClearSecrets: make(map[string]bool),
	}
	s.runtime.ConfiguredSecrets = secretSet(snapshot.ConfiguredSecrets)
	s.runtime.CandidateRevision = candidateRevision(snapshot.ActiveRevision, snapshot.WorkingRevision)
	s.runtime.Dirty = false
	s.runtime.Busy = false
	s.runtime.Err = ""
	s.runtime.FieldErrors = nil
	s.runtime.Notice = ""
}

func (s *Store) UpdateRuntimeDraft(draft RuntimeDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime.Draft = cloneRuntimeDraft(draft)
	s.runtime.Dirty = !sameRuntimeValue(s.runtime.Value, s.runtime.Draft.Value) ||
		runtimeSecretDraftPresent(s.runtime.Draft.Value) ||
		anyClearSecret(s.runtime.Draft.ClearSecrets)
}

func (s *Store) DiscardRuntimeDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime.Draft = RuntimeDraft{
		Value:        cloneRuntimeValue(s.runtime.Value),
		ClearSecrets: make(map[string]bool),
	}
	s.runtime.Dirty = false
	s.runtime.Err = ""
	s.runtime.FieldErrors = nil
	s.runtime.Notice = ""
}

func (s *Store) BeginRuntimeAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtime.Busy || s.runtime.Loading {
		return false
	}
	s.runtime.Busy = true
	s.runtime.Err = ""
	s.runtime.FieldErrors = nil
	s.runtime.Notice = ""
	return true
}

func (s *Store) FinishRuntimeSave(
	result api.ModuleSaveResult,
	value api.RuntimeValue,
	secrets map[string]string,
	clearSecrets []string,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for path := range secrets {
		s.runtime.ConfiguredSecrets[path] = true
	}
	for _, path := range clearSecrets {
		delete(s.runtime.ConfiguredSecrets, path)
	}
	value = sanitizeRuntimeValue(normalizeRuntimeValue(value))
	s.runtime.ActiveRevision = result.ActiveRevision
	s.runtime.RunningRevision = result.RunningRevision
	s.runtime.WorkingRevision = result.Revision
	s.runtime.PendingRestart = result.PendingRestart
	s.runtime.Value = cloneRuntimeValue(value)
	s.runtime.Draft = RuntimeDraft{
		Value:        cloneRuntimeValue(value),
		ClearSecrets: make(map[string]bool),
	}
	s.runtime.CandidateRevision = result.Revision
	s.runtime.Dirty = false
	s.runtime.Busy = false
	s.runtime.Err = ""
	s.runtime.FieldErrors = nil
	s.runtime.Notice = "已生成候选版本 v" + strconv.FormatUint(result.Revision, 10)
}

func (s *Store) FinishRuntimeActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateModuleViewsExceptLocked(
		PageRuntime,
		result.ActiveRevision,
		result.RunningRevision,
		result.PendingRestart,
	)
	s.runtime.ActiveRevision = result.ActiveRevision
	s.runtime.RunningRevision = result.RunningRevision
	s.runtime.WorkingRevision = result.ActiveRevision
	s.runtime.PendingRestart = result.PendingRestart
	s.runtime.CandidateRevision = 0
	s.runtime.Dirty = false
	s.runtime.Busy = false
	s.runtime.Err = ""
	s.runtime.FieldErrors = nil
	s.runtime.Notice = activationNotice(result)
}

func (s *Store) FailRuntimeAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.runtime.Err = apiErr.Error()
		s.runtime.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.runtime.Err = err.Error()
	s.runtime.FieldErrors = nil
}

func normalizeRuntimeValue(value api.RuntimeValue) api.RuntimeValue {
	value = cloneRuntimeValue(value)
	if value.WebSocket == nil {
		value.WebSocket = &api.WebSocket{}
	}
	ws := value.WebSocket
	if ws.Host == "" {
		ws.Host = "0.0.0.0"
	}
	if ws.Port == 0 {
		ws.Port = 8765
	}
	if ws.Path == "" {
		ws.Path = "/ws"
	}
	if !strings.HasPrefix(ws.Path, "/") {
		ws.Path = "/" + ws.Path
	}
	if ws.ReadTimeout <= 0 {
		ws.ReadTimeout = 60
	}
	if ws.WriteTimeout <= 0 {
		ws.WriteTimeout = 10
	}
	if ws.MaxClients <= 0 {
		ws.MaxClients = 100
	}
	if ws.SendBuffer <= 0 {
		ws.SendBuffer = 256
	}
	if ws.HeartbeatInterval <= 0 {
		ws.HeartbeatInterval = 30
	}
	if ws.StreamCoalesceMs <= 0 {
		ws.StreamCoalesceMs = 50
	}
	if ws.StreamCoalesceMaxBytes <= 0 {
		ws.StreamCoalesceMaxBytes = 4096
	}
	if ws.Channel == "" {
		ws.Channel = "ws"
	}
	if ws.MaxUploadSize <= 0 {
		ws.MaxUploadSize = 50 << 20
	}
	if ws.FileTTL <= 0 {
		ws.FileTTL = 86400
	}
	if ws.PageRouter == nil {
		ws.PageRouter = &api.PageRouter{}
	}
	pageRouter := ws.PageRouter
	if pageRouter.Model == "" {
		pageRouter.Model = "decision-model-preview"
	}
	if pageRouter.Timeout <= 0 {
		pageRouter.Timeout = 8
	}
	if pageRouter.MaxPages <= 0 {
		pageRouter.MaxPages = 60
	}
	if pageRouter.MaxActions <= 0 {
		pageRouter.MaxActions = 40
	}
	if value.Delegation == nil {
		value.Delegation = &api.Delegation{}
	}
	if value.TwinRunner == nil {
		value.TwinRunner = &api.TwinRunner{}
	}
	twinRunner := value.TwinRunner
	if twinRunner.ReadyTimeoutSeconds <= 0 {
		twinRunner.ReadyTimeoutSeconds = 10
	}
	if twinRunner.RequestTimeoutSeconds <= 0 {
		twinRunner.RequestTimeoutSeconds = 15
	}
	if twinRunner.IdleCloseSeconds <= 0 {
		twinRunner.IdleCloseSeconds = 600
	}
	if value.MCPServer == nil {
		value.MCPServer = &api.MCPServerConfig{}
	}
	server := value.MCPServer
	if server.Name == "" {
		server.Name = "buibui"
	}
	if server.Port <= 0 {
		server.Port = 9090
	}
	if server.Version == "" {
		server.Version = "1.0.0"
	}
	if server.BaseURL == "" {
		server.BaseURL = "http://localhost"
	}
	if server.Host == "" {
		server.Host = "http://127.0.0.1:9090"
	}
	if server.Issuer == "" {
		server.Issuer = "https://localhost"
	}
	if server.Audience == "" {
		server.Audience = server.Host
	}
	if server.JWKSURL == "" {
		server.JWKSURL = strings.TrimSuffix(server.Issuer, "/") + "/.well-known/jwks.json"
	}
	return value
}

func sanitizeRuntimeValue(value api.RuntimeValue) api.RuntimeValue {
	value = cloneRuntimeValue(value)
	if value.WebSocket != nil && value.WebSocket.PageRouter != nil {
		value.WebSocket.PageRouter.APIKey = ""
	}
	if value.TwinRunner != nil {
		value.TwinRunner.Secret = ""
	}
	if value.MCPServer != nil {
		value.MCPServer.ClientSecret = ""
	}
	return value
}

func sameRuntimeValue(left, right api.RuntimeValue) bool {
	return reflect.DeepEqual(sanitizeRuntimeValue(left), sanitizeRuntimeValue(right))
}

func runtimeSecretDraftPresent(value api.RuntimeValue) bool {
	if value.WebSocket != nil && value.WebSocket.PageRouter != nil &&
		value.WebSocket.PageRouter.APIKey != "" {
		return true
	}
	if value.TwinRunner != nil && value.TwinRunner.Secret != "" {
		return true
	}
	return value.MCPServer != nil && value.MCPServer.ClientSecret != ""
}

func cloneRuntimeDraft(draft RuntimeDraft) RuntimeDraft {
	return RuntimeDraft{
		Value:        cloneRuntimeValue(draft.Value),
		ClearSecrets: cloneBoolMap(draft.ClearSecrets),
		Note:         draft.Note,
	}
}

func cloneRuntimeValue(value api.RuntimeValue) api.RuntimeValue {
	if value.WebSocket != nil {
		ws := *value.WebSocket
		ws.AllowOrigins = append([]string(nil), ws.AllowOrigins...)
		if ws.StreamCoalesce != nil {
			enabled := *ws.StreamCoalesce
			ws.StreamCoalesce = &enabled
		}
		if ws.PageRouter != nil {
			router := *ws.PageRouter
			if router.DeepAction != nil {
				value := *router.DeepAction
				router.DeepAction = &value
			}
			if router.Annotate != nil {
				value := *router.Annotate
				router.Annotate = &value
			}
			ws.PageRouter = &router
		}
		value.WebSocket = &ws
	}
	if value.Delegation != nil {
		delegation := *value.Delegation
		value.Delegation = &delegation
	}
	if value.TwinRunner != nil {
		twinRunner := *value.TwinRunner
		value.TwinRunner = &twinRunner
	}
	if value.MCPServer != nil {
		server := *value.MCPServer
		if server.UserMap != nil {
			server.UserMap = cloneStringMap(server.UserMap)
		}
		value.MCPServer = &server
	}
	return value
}

func cloneRuntimePage(page RuntimePage) RuntimePage {
	page.Value = cloneRuntimeValue(page.Value)
	page.Draft = cloneRuntimeDraft(page.Draft)
	page.ConfiguredSecrets = cloneBoolMap(page.ConfiguredSecrets)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}
