package adminapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

type Options struct {
	Address         string
	AuthKey         []byte
	Config          *config.Service
	Sessions        db.ISession
	RunningRevision uint64
	Logger          *slog.Logger
}

// HotApplyResult 是激活后热应用的结果。
type HotApplyResult struct {
	Applied         bool
	RunningRevision uint64
	PendingRestart  bool
}

// HotApplier 把激活后的配置热应用到已运行的业务对象。
type HotApplier interface {
	ApplyActivation(ctx context.Context, revisionID uint64, cfg *config.RuntimeConfig) HotApplyResult
}

type Server struct {
	opts       Options
	auth       *Authenticator
	httpServer *http.Server
	listener   net.Listener
	running    atomic.Uint64

	hotMu      sync.RWMutex
	hotApplier HotApplier

	taskMu sync.RWMutex
	tasks  TaskService
}

func New(opts Options) (*Server, error) {
	if opts.Config == nil {
		return nil, errors.New("config service is required")
	}
	auth, err := NewAuthenticator(opts.AuthKey)
	if err != nil {
		return nil, err
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	server := &Server{
		opts: opts,
		auth: auth,
	}
	server.running.Store(opts.RunningRevision)
	return server, nil
}

// SetHotApplier 在业务对象装配完成后注入热应用入口。
func (s *Server) SetHotApplier(applier HotApplier) {
	s.hotMu.Lock()
	s.hotApplier = applier
	s.hotMu.Unlock()
}

func (s *Server) hot() HotApplier {
	s.hotMu.RLock()
	defer s.hotMu.RUnlock()
	return s.hotApplier
}

// SetTaskService 在定时任务管理器装配完成后注入任务配置入口。
func (s *Server) SetTaskService(tasks TaskService) {
	s.taskMu.Lock()
	s.tasks = tasks
	s.taskMu.Unlock()
}

func (s *Server) taskService() TaskService {
	s.taskMu.RLock()
	defer s.taskMu.RUnlock()
	return s.tasks
}

// RunningRevision 返回当前已完整生效的版本。
func (s *Server) RunningRevision() uint64 {
	return s.running.Load()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/v1/config", s.handleConfig)
	mux.HandleFunc("GET /admin/v1/config/revisions", s.handleConfigRevisions)
	mux.HandleFunc("GET /admin/v1/config/{module}", s.handleConfigModule)
	mux.HandleFunc("PUT /admin/v1/config/{module}", s.handleConfigModuleUpdate)
	mux.HandleFunc("POST /admin/v1/config/revisions/{id}/activate", s.handleActivateRevision)
	mux.HandleFunc("GET /admin/v1/runtime/config", s.handleRuntimeConfig)
	mux.HandleFunc("GET /admin/v1/tasks", s.handleTaskList)
	mux.HandleFunc("GET /admin/v1/tasks/sessions", s.handleTaskSessionSearch)
	mux.HandleFunc("POST /admin/v1/tasks", s.handleTaskCreate)
	mux.HandleFunc("PUT /admin/v1/tasks/{id}", s.handleTaskUpdate)
	mux.HandleFunc("DELETE /admin/v1/tasks/{id}", s.handleTaskDelete)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.auth.Authenticate(r); err != nil {
			if errors.Is(err, ErrAuthReplayed) {
				writeError(w, http.StatusUnauthorized, "admin_auth_replayed", "管理认证 Nonce 已使用")
				return
			}
			writeError(w, http.StatusUnauthorized, "admin_auth_failed", "管理认证失败")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) Start(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.opts.Address)
	if err != nil {
		return fmt.Errorf("listen admin API: %w", err)
	}
	s.listener = listener
	s.httpServer = &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := s.httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.opts.Logger.Error("admin API server stopped unexpectedly", "error", err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Stop(shutdownCtx)
	}()
	return nil
}

func (s *Server) Stop(ctx context.Context) error {
	if s.httpServer == nil {
		return nil
	}
	return s.httpServer.Shutdown(ctx)
}

func (s *Server) Address() string {
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return s.opts.Address
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	revisionID, runtime, err := s.opts.Config.LoadActive(r.Context())
	if err != nil {
		if errors.Is(err, db.ErrConfigActiveNotFound) {
			writeError(w, http.StatusNotFound, "revision_not_found", "active 配置版本不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "读取配置失败")
		return
	}
	config.RedactRuntime(runtime)
	w.Header().Set("ETag", fmt.Sprintf("%q", fmt.Sprint(revisionID)))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dataResponse{Data: runtime})
}

func (s *Server) handleRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	activeRevision, err := s.opts.Config.ActiveRevision(r.Context())
	if err != nil {
		if errors.Is(err, db.ErrConfigActiveNotFound) {
			writeError(w, http.StatusNotFound, "revision_not_found", "active 配置版本不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "读取运行状态失败")
		return
	}
	runningRevision := s.RunningRevision()
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"activeRevision":  activeRevision,
		"runningRevision": runningRevision,
		"pendingRestart":  activeRevision != runningRevision,
	}})
}
