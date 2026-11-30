package state

import (
	"sync"

	"github.com/kinwyb/buibuiCodex/config-admin/internal/api"
)

type Page string

const (
	PageOverview  Page = "overview"
	PageAgents    Page = "agents"
	PageProviders Page = "providers"
	PageMCP       Page = "mcp"
	PageChannels  Page = "channels"
	PageRuntime   Page = "runtime"
	PageHistory   Page = "history"
)

// Snapshot 是 view 一次构建看到的状态副本。
type Snapshot struct {
	Page     Page
	Overview api.Overview
	Loading  bool
	Err      string
}

// Store 保存原生界面状态，并允许 REST goroutine 安全地提交结果。
type Store struct {
	mu       sync.Mutex
	page     Page
	overview api.Overview
	loading  bool
	err      string
}

func New() *Store {
	return &Store{page: PageOverview}
}

func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{
		Page:     s.page,
		Overview: s.overview,
		Loading:  s.loading,
		Err:      s.err,
	}
}

func (s *Store) SetPage(page Page) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.page = page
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
