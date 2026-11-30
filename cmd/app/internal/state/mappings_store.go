package state

import (
	"errors"
	"strconv"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// MappingDraft 是用户映射 Inspector 中的配置。
type MappingDraft struct {
	OriginalIndex int
	New           bool
	Type          string
	Scope         string
	Source        string
	Target        string
	Note          string
}

// MappingPage 是用户映射模块列表、编辑器和发布状态。
type MappingPage struct {
	Loaded            bool
	Loading           bool
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	Items             []api.UserMapping
	AccountOptions    []string
	Selected          int
	Draft             MappingDraft
	CandidateRevision uint64
	Dirty             bool
	Busy              bool
	Err               string
	FieldErrors       []api.ErrorField
	Notice            string
}

func (s *Store) MappingsLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mappings.Loaded
}

func (s *Store) BeginMappingsLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mappings.Loading || s.mappings.Busy {
		return false
	}
	s.mappings.Loading = true
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil
	return true
}

func (s *Store) FinishMappings(snapshot api.UserMappingsSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mappings.Loading = false
	if err != nil {
		s.mappings.Err = err.Error()
		return
	}
	s.mappings.Loaded = true
	s.mappings.ActiveRevision = snapshot.ActiveRevision
	s.mappings.RunningRevision = snapshot.RunningRevision
	s.mappings.WorkingRevision = snapshot.WorkingRevision
	s.mappings.PendingRestart = snapshot.PendingRestart
	s.mappings.Items = append([]api.UserMapping(nil), snapshot.Value.Mappings...)
	s.mappings.AccountOptions = append([]string(nil), snapshot.AccountOptions...)
	s.mappings.CandidateRevision = candidateRevision(snapshot.ActiveRevision, snapshot.WorkingRevision)
	s.mappings.Dirty = false
	s.mappings.Busy = false
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil

	selected := s.mappings.Selected
	if selected < 0 || selected >= len(s.mappings.Items) {
		selected = -1
		if len(s.mappings.Items) > 0 {
			selected = 0
		}
	}
	s.selectMappingLocked(selected)
}

func (s *Store) SelectMapping(index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.mappings.Items) {
		return
	}
	s.selectMappingLocked(index)
}

func (s *Store) selectMappingLocked(index int) {
	s.mappings.Selected = index
	if index < 0 || index >= len(s.mappings.Items) {
		s.mappings.Draft = MappingDraft{OriginalIndex: -1}
		return
	}
	item := s.mappings.Items[index]
	s.mappings.Draft = MappingDraft{
		OriginalIndex: index,
		Type:          item.Type,
		Scope:         item.Scope,
		Source:        item.Source,
		Target:        item.Target,
	}
	s.mappings.Dirty = false
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil
	s.mappings.Notice = ""
}

func (s *Store) DiscardMappingDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selectMappingLocked(s.mappings.Selected)
}

func (s *Store) NewMapping() {
	s.mu.Lock()
	defer s.mu.Unlock()
	scope := "mcp_server"
	s.mappings.Selected = -1
	s.mappings.Draft = MappingDraft{
		OriginalIndex: -1,
		New:           true,
		Type:          "mcp",
		Scope:         scope,
	}
	s.mappings.Dirty = true
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil
	s.mappings.Notice = ""
}

func (s *Store) UpdateMappingDraft(draft MappingDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mappings.Draft = draft
	if draft.New || draft.OriginalIndex < 0 || draft.OriginalIndex >= len(s.mappings.Items) {
		s.mappings.Dirty = true
		return
	}
	item := s.mappings.Items[draft.OriginalIndex]
	s.mappings.Dirty = draft.Type != item.Type ||
		draft.Scope != item.Scope ||
		draft.Source != item.Source ||
		draft.Target != item.Target
}

func (s *Store) BeginMappingAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mappings.Busy || s.mappings.Loading {
		return false
	}
	s.mappings.Busy = true
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil
	s.mappings.Notice = ""
	return true
}

func (s *Store) FinishMappingSave(
	result api.ModuleSaveResult,
	value api.UserMappingsValue,
	draft MappingDraft,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mappings.ActiveRevision = result.ActiveRevision
	s.mappings.RunningRevision = result.RunningRevision
	s.mappings.WorkingRevision = result.Revision
	s.mappings.PendingRestart = result.PendingRestart
	s.mappings.Items = append([]api.UserMapping(nil), value.Mappings...)
	s.mappings.CandidateRevision = result.Revision
	s.mappings.Dirty = false
	s.mappings.Busy = false
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil

	selected := -1
	for i, item := range s.mappings.Items {
		if item.Type == draft.Type && item.Scope == draft.Scope && item.Source == draft.Source {
			selected = i
			break
		}
	}
	s.selectMappingLocked(selected)
	s.mappings.Notice = "已生成候选版本 v" + strconv.FormatUint(result.Revision, 10)
}

func (s *Store) FinishMappingActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateModuleViewsExceptLocked(
		PageMappings,
		result.ActiveRevision,
		result.RunningRevision,
		result.PendingRestart,
	)
	s.mappings.ActiveRevision = result.ActiveRevision
	s.mappings.RunningRevision = result.RunningRevision
	s.mappings.WorkingRevision = result.ActiveRevision
	s.mappings.PendingRestart = result.PendingRestart
	s.mappings.CandidateRevision = 0
	s.mappings.Dirty = false
	s.mappings.Busy = false
	s.mappings.Err = ""
	s.mappings.FieldErrors = nil
	if result.PendingRestart {
		s.mappings.Notice = "配置已激活，等待业务服务重启"
	} else {
		s.mappings.Notice = "配置已激活"
	}
}

func (s *Store) FailMappingAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mappings.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.mappings.Err = apiErr.Error()
		s.mappings.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.mappings.Err = err.Error()
	s.mappings.FieldErrors = nil
}

func cloneMappingPage(page MappingPage) MappingPage {
	page.Items = append([]api.UserMapping(nil), page.Items...)
	page.AccountOptions = append([]string(nil), page.AccountOptions...)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}
