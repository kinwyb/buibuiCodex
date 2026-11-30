package state

import (
	"strconv"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// HistoryPage 是发布历史列表、回滚确认和版本状态。
type HistoryPage struct {
	Loaded          bool
	Loading         bool
	ActiveRevision  uint64
	RunningRevision uint64
	PendingRestart  bool
	Items           []api.RevisionSummary
	Selected        uint64
	ConfirmRevision uint64
	Busy            bool
	Err             string
	Notice          string
}

func (s *Store) HistoryLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.history.Loaded
}

func (s *Store) BeginHistoryLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.history.Loading || s.history.Busy {
		return false
	}
	s.history.Loading = true
	s.history.Err = ""
	return true
}

func (s *Store) FinishHistory(snapshot api.HistorySnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history.Loading = false
	if err != nil {
		s.history.Err = err.Error()
		return
	}
	s.history.Loaded = true
	s.history.ActiveRevision = snapshot.ActiveRevision
	s.history.RunningRevision = snapshot.RunningRevision
	s.history.PendingRestart = snapshot.PendingRestart
	s.history.Items = append([]api.RevisionSummary(nil), snapshot.Revisions...)
	s.history.Busy = false
	s.history.ConfirmRevision = 0
	s.history.Err = ""

	if findRevision(s.history.Items, s.history.Selected) == nil {
		s.history.Selected = snapshot.ActiveRevision
		if findRevision(s.history.Items, s.history.Selected) == nil && len(s.history.Items) > 0 {
			s.history.Selected = s.history.Items[0].Revision
		}
	}
}

func (s *Store) SelectHistoryRevision(revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.history.Busy || findRevision(s.history.Items, revision) == nil {
		return
	}
	s.history.Selected = revision
	s.history.ConfirmRevision = 0
	s.history.Err = ""
	s.history.Notice = ""
}

func (s *Store) RequestHistoryActivate(revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.history.Busy || s.history.Loading || revision == 0 || revision == s.history.ActiveRevision {
		return
	}
	if findRevision(s.history.Items, revision) == nil {
		return
	}
	s.history.Selected = revision
	s.history.ConfirmRevision = revision
}

func (s *Store) CancelHistoryActivate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history.ConfirmRevision = 0
}

func (s *Store) BeginHistoryAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.history.Busy || s.history.Loading {
		return false
	}
	s.history.Busy = true
	s.history.ConfirmRevision = 0
	s.history.Err = ""
	s.history.Notice = ""
	return true
}

func (s *Store) FinishHistoryActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history.ActiveRevision = result.ActiveRevision
	s.history.RunningRevision = result.RunningRevision
	s.history.PendingRestart = result.PendingRestart
	s.history.Busy = false
	s.history.Err = ""
	s.history.Selected = result.ActiveRevision
	for i := range s.history.Items {
		s.history.Items[i].Active = s.history.Items[i].Revision == result.ActiveRevision
		s.history.Items[i].Running = s.history.Items[i].Revision == result.RunningRevision
	}
	if result.PendingRestart {
		s.history.Notice = "v" + strconv.FormatUint(result.ActiveRevision, 10) +
			" 已激活，等待业务服务重启"
	} else {
		s.history.Notice = "v" + strconv.FormatUint(result.ActiveRevision, 10) + " 已激活"
	}
	s.invalidateModuleViewsLocked(result.ActiveRevision, result.RunningRevision, result.PendingRestart)
}

func (s *Store) FailHistoryAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history.Busy = false
	s.history.ConfirmRevision = 0
	s.history.Err = err.Error()
}

func (s *Store) invalidateModuleViewsLocked(active, running uint64, pending bool) {
	if s.overview.RuntimeLoaded {
		s.overview.ActiveRevision = active
		s.overview.RunningRevision = running
		s.overview.PendingRestart = pending
	}
	// 回滚会改变所有配置域的完整快照，旧页面内容不能再用于保存。
	s.agents = AgentPage{}
	s.providers = ProviderPage{}
	s.mcp = MCPPage{}
	s.channels = ChannelPage{}
	s.runtime = RuntimePage{}
}

func cloneHistoryPage(page HistoryPage) HistoryPage {
	page.Items = append([]api.RevisionSummary(nil), page.Items...)
	return page
}

func findRevision(items []api.RevisionSummary, revision uint64) *api.RevisionSummary {
	for i := range items {
		if items[i].Revision == revision {
			return &items[i]
		}
	}
	return nil
}
