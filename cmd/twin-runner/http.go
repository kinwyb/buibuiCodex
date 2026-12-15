package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
)

const maxRequestBodyBytes = 1 << 20

type httpServer struct {
	cfg      Config
	sessions *sessionManager
	logger   *slog.Logger
	mux      *http.ServeMux
}

type okResponse struct {
	OK bool `json:"ok"`
}

type errorResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

type closeAllResponse struct {
	OK     bool `json:"ok"`
	Closed int  `json:"closed"`
}

type sessionsResponse struct {
	Sessions []SessionInfo `json:"sessions"`
	Count    int           `json:"count"`
	MaxPages int           `json:"maxPages"`
}

// NewHTTPHandler 构建 twin-runner 的控制面 HTTP Handler。
func NewHTTPHandler(cfg Config, sessions *sessionManager, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	server := &httpServer{
		cfg:      cfg,
		sessions: sessions,
		logger:   logger,
		mux:      http.NewServeMux(),
	}
	server.mux.HandleFunc("POST /v1/sessions/open", server.requireAuth(server.handleOpen))
	server.mux.HandleFunc("POST /v1/sessions/active", server.requireAuth(server.handleActive))
	server.mux.HandleFunc("POST /v1/sessions/close", server.requireAuth(server.handleClose))
	server.mux.HandleFunc("POST /v1/sessions/close-all", server.requireAuth(server.handleCloseAll))
	server.mux.HandleFunc("GET /v1/sessions", server.requireAuth(server.handleSessions))
	server.mux.HandleFunc("GET /v1/health", server.handleHealth)
	return server
}

func (s *httpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *httpServer) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			s.logger.Warn("unauthorized request", "method", r.Method, "path", r.URL.Path)
			writeJSON(w, http.StatusUnauthorized, errorResponse{OK: false, Error: "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *httpServer) authorized(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.Secret)) == 1
}

func (s *httpServer) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req OpenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			OK:      false,
			Error:   "invalid_request",
			Message: "invalid JSON request body",
		})
		return
	}
	if err := s.sessions.Open(r.Context(), req); err != nil {
		status, code, message := sessionErrorResponse(err)
		writeJSON(w, status, errorResponse{OK: false, Error: code, Message: message})
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *httpServer) handleClose(w http.ResponseWriter, r *http.Request) {
	var req CloseRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			OK:      false,
			Error:   "invalid_request",
			Message: "invalid JSON request body",
		})
		return
	}
	if err := s.sessions.Close(req.UserID, req.Reason); err != nil {
		status, code, message := sessionErrorResponse(err)
		writeJSON(w, status, errorResponse{OK: false, Error: code, Message: message})
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *httpServer) handleActive(w http.ResponseWriter, r *http.Request) {
	var req ActiveRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			OK:      false,
			Error:   "invalid_request",
			Message: "invalid JSON request body",
		})
		return
	}
	if err := s.sessions.SetActive(req.UserID, req.Active); err != nil {
		status, code, message := sessionErrorResponse(err)
		writeJSON(w, status, errorResponse{OK: false, Error: code, Message: message})
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *httpServer) handleCloseAll(w http.ResponseWriter, r *http.Request) {
	var req CloseAllRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			OK:      false,
			Error:   "invalid_request",
			Message: "invalid JSON request body",
		})
		return
	}
	closed, err := s.sessions.CloseAll(req.Reason)
	if err != nil {
		status, code, message := sessionErrorResponse(err)
		writeJSON(w, status, errorResponse{OK: false, Error: code, Message: message})
		return
	}
	writeJSON(w, http.StatusOK, closeAllResponse{OK: true, Closed: closed})
}

func (s *httpServer) handleSessions(w http.ResponseWriter, _ *http.Request) {
	sessions := s.sessions.Sessions()
	writeJSON(w, http.StatusOK, sessionsResponse{
		Sessions: sessions,
		Count:    len(sessions),
		MaxPages: s.cfg.MaxPages,
	})
}

func (s *httpServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.sessions.Health(r.Context()))
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	if contentType := r.Header.Get("Content-Type"); contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || mediaType != "application/json" {
			return errors.New("content type must be application/json")
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("request body contains multiple JSON values")
		}
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func sessionErrorResponse(err error) (status int, code, message string) {
	switch {
	case errors.Is(err, ErrInvalidUserID):
		return http.StatusBadRequest, "invalid_user_id", "userID must match [A-Za-z0-9-]{1,64}"
	case errors.Is(err, ErrInvalidRequest):
		return http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, ErrCapacityExhausted):
		return http.StatusTooManyRequests, "capacity_exhausted", "maximum page capacity reached"
	case errors.Is(err, ErrOpenFailed):
		return http.StatusInternalServerError, "open_failed", "failed to open browser page"
	default:
		return http.StatusInternalServerError, "open_failed", "failed to open browser page"
	}
}
