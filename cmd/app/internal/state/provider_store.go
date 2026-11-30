package state

import (
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// ProviderDraft 是 Provider Inspector 中的配置。
type ProviderDraft struct {
	OriginalName     string
	New              bool
	Name             string
	Kind             string
	APIBaseURL       string
	DefaultModel     string
	APIKey           string
	APIKeyConfigured bool
	ClearAPIKey      bool
	IsDefault        bool
	Note             string
}

// ProviderItem 是 Provider 列表中的一项。
type ProviderItem struct {
	Name             string
	Value            api.Provider
	SecretConfigured bool
}

// ProviderPage 是 Provider 模块列表、编辑器和发布状态。
type ProviderPage struct {
	Loaded            bool
	Loading           bool
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	DefaultProvider   string
	Items             []ProviderItem
	ConfiguredSecrets map[string]bool
	Selected          string
	Draft             ProviderDraft
	CandidateRevision uint64
	Dirty             bool
	Busy              bool
	Err               string
	FieldErrors       []api.ErrorField
	Notice            string
}

func (s *Store) ProvidersLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providers.Loaded
}

func (s *Store) BeginProvidersLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.providers.Loading || s.providers.Busy {
		return false
	}
	s.providers.Loading = true
	s.providers.Err = ""
	s.providers.FieldErrors = nil
	return true
}

func (s *Store) FinishProviders(snapshot api.ProvidersSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers.Loading = false
	if err != nil {
		s.providers.Err = err.Error()
		return
	}
	s.providers.Loaded = true
	s.providers.ActiveRevision = snapshot.ActiveRevision
	s.providers.RunningRevision = snapshot.RunningRevision
	s.providers.WorkingRevision = snapshot.WorkingRevision
	s.providers.PendingRestart = snapshot.PendingRestart
	s.providers.DefaultProvider = snapshot.Value.Provider
	s.providers.ConfiguredSecrets = secretSet(snapshot.ConfiguredSecrets)
	s.providers.Items = providerItems(snapshot.Value, s.providers.ConfiguredSecrets)
	s.providers.CandidateRevision = candidateRevision(snapshot.ActiveRevision, snapshot.WorkingRevision)
	s.providers.Dirty = false
	s.providers.Busy = false
	s.providers.Err = ""
	s.providers.FieldErrors = nil

	selected := s.providers.Selected
	if findProviderItem(s.providers.Items, selected) == nil {
		selected = s.providers.DefaultProvider
		if findProviderItem(s.providers.Items, selected) == nil && len(s.providers.Items) > 0 {
			selected = s.providers.Items[0].Name
		}
	}
	s.selectProviderLocked(selected)
}

func (s *Store) SelectProvider(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if findProviderItem(s.providers.Items, name) == nil {
		return
	}
	s.selectProviderLocked(name)
}

func (s *Store) DiscardProviderDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := s.providers.Draft.OriginalName
	if findProviderItem(s.providers.Items, name) == nil {
		name = s.providers.DefaultProvider
		if findProviderItem(s.providers.Items, name) == nil && len(s.providers.Items) > 0 {
			name = s.providers.Items[0].Name
		}
	}
	s.selectProviderLocked(name)
}

func (s *Store) selectProviderLocked(name string) {
	s.providers.Selected = name
	item := findProviderItem(s.providers.Items, name)
	if item == nil {
		s.providers.Draft = ProviderDraft{}
		return
	}
	s.providers.Draft = providerDraftFromItem(*item, s.providers.DefaultProvider == name)
	s.providers.Dirty = false
	s.providers.Err = ""
	s.providers.FieldErrors = nil
	s.providers.Notice = ""
}

func (s *Store) NewProvider() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers.Selected = ""
	s.providers.Draft = ProviderDraft{New: true}
	s.providers.Dirty = true
	s.providers.Err = ""
	s.providers.FieldErrors = nil
	s.providers.Notice = ""
}

func (s *Store) UpdateProviderDraft(draft ProviderDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers.Draft = draft
	if draft.New {
		s.providers.Dirty = true
		return
	}
	item := findProviderItem(s.providers.Items, draft.OriginalName)
	s.providers.Dirty = item == nil ||
		draft.Name != item.Name ||
		draft.Kind != item.Value.Provider ||
		draft.APIBaseURL != item.Value.APIBaseURL ||
		draft.DefaultModel != item.Value.DefaultModel ||
		draft.APIKey != "" ||
		draft.ClearAPIKey ||
		draft.IsDefault != (s.providers.DefaultProvider == item.Name)
}

func (s *Store) BeginProviderAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.providers.Busy || s.providers.Loading {
		return false
	}
	s.providers.Busy = true
	s.providers.Err = ""
	s.providers.FieldErrors = nil
	s.providers.Notice = ""
	return true
}

func (s *Store) FinishProviderSave(result api.ModuleSaveResult, value api.ProvidersValue, secretConfigured bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers.ActiveRevision = result.ActiveRevision
	s.providers.RunningRevision = result.RunningRevision
	s.providers.WorkingRevision = result.Revision
	s.providers.PendingRestart = result.PendingRestart
	s.providers.DefaultProvider = value.Provider
	name := s.providers.Draft.Name
	path := SecretPath("providers", name, "api_key")
	if secretConfigured {
		s.providers.ConfiguredSecrets[path] = true
	} else if s.providers.Draft.ClearAPIKey {
		delete(s.providers.ConfiguredSecrets, path)
	}
	s.providers.Items = providerItems(value, s.providers.ConfiguredSecrets)
	s.providers.CandidateRevision = result.Revision
	s.providers.Selected = name
	if item := findProviderItem(s.providers.Items, name); item != nil {
		s.providers.Draft = providerDraftFromItem(*item, value.Provider == name)
	}
	s.providers.Dirty = false
	s.providers.Busy = false
	s.providers.Err = ""
	s.providers.FieldErrors = nil
	s.providers.Notice = "已生成候选版本 v" + strconv.FormatUint(result.Revision, 10)
}

func (s *Store) FinishProviderActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateModuleViewsExceptLocked(
		PageProviders,
		result.ActiveRevision,
		result.RunningRevision,
		result.PendingRestart,
	)
	s.providers.ActiveRevision = result.ActiveRevision
	s.providers.RunningRevision = result.RunningRevision
	s.providers.WorkingRevision = result.ActiveRevision
	s.providers.PendingRestart = result.PendingRestart
	s.providers.CandidateRevision = 0
	s.providers.Dirty = false
	s.providers.Busy = false
	s.providers.Err = ""
	s.providers.FieldErrors = nil
	if result.PendingRestart {
		s.providers.Notice = "配置已激活，等待业务服务重启"
	} else {
		s.providers.Notice = "配置已激活"
	}
}

func (s *Store) FailProviderAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.providers.Err = apiErr.Error()
		s.providers.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.providers.Err = err.Error()
	s.providers.FieldErrors = nil
}

func providerItems(value api.ProvidersValue, configured map[string]bool) []ProviderItem {
	names := make([]string, 0, len(value.Providers))
	for name := range value.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	items := make([]ProviderItem, 0, len(names))
	for _, name := range names {
		items = append(items, ProviderItem{
			Name:             name,
			Value:            value.Providers[name],
			SecretConfigured: configured[SecretPath("providers", name, "api_key")],
		})
	}
	return items
}

func providerDraftFromItem(item ProviderItem, isDefault bool) ProviderDraft {
	return ProviderDraft{
		OriginalName:     item.Name,
		Name:             item.Name,
		Kind:             item.Value.Provider,
		APIBaseURL:       item.Value.APIBaseURL,
		DefaultModel:     item.Value.DefaultModel,
		APIKeyConfigured: item.SecretConfigured,
		IsDefault:        isDefault,
	}
}

func findProviderItem(items []ProviderItem, name string) *ProviderItem {
	for i := range items {
		if items[i].Name == name {
			return &items[i]
		}
	}
	return nil
}

func cloneProviderPage(page ProviderPage) ProviderPage {
	page.Items = append([]ProviderItem(nil), page.Items...)
	page.ConfiguredSecrets = cloneBoolMap(page.ConfiguredSecrets)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}

func cloneBoolMap(values map[string]bool) map[string]bool {
	if values == nil {
		return nil
	}
	result := make(map[string]bool, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func secretSet(paths []string) map[string]bool {
	result := make(map[string]bool, len(paths))
	for _, path := range paths {
		result[path] = true
	}
	return result
}

// SecretPath 按管理 API 的转义规则拼接敏感字段路径。
func SecretPath(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, part := range parts {
		part = strings.ReplaceAll(part, `\`, `\\`)
		escaped[i] = strings.ReplaceAll(part, `.`, `\.`)
	}
	return strings.Join(escaped, ".")
}
