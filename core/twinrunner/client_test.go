package twinrunner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientOpenSuccess(t *testing.T) {
	var got OpenRequest
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/open" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL+"/", "secret-1", time.Second)
	if err := client.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok", Mode: "read"}); err != nil {
		t.Fatalf("Open error = %v", err)
	}
	if auth != "Bearer secret-1" {
		t.Fatalf("Authorization = %q", auth)
	}
	if got.UserID != "E001" || got.Token != "tok" || got.Mode != "read" {
		t.Fatalf("OpenRequest = %+v", got)
	}
}

func TestClientCloseCloseAllHealth(t *testing.T) {
	var closeReq CloseRequest
	var closeAllReq CloseAllRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-2" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/sessions/close":
			if err := json.NewDecoder(r.Body).Decode(&closeReq); err != nil {
				t.Errorf("decode close body: %v", err)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/sessions/close-all":
			if err := json.NewDecoder(r.Body).Decode(&closeAllReq); err != nil {
				t.Errorf("decode close-all body: %v", err)
			}
			_, _ = w.Write([]byte(`{"ok":true,"closed":2}`))
		case "/v1/health":
			_, _ = w.Write([]byte(`{"ok":true,"browserConnected":true,"sessions":2,"maxPages":8}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL, "secret-2", time.Second)
	if err := client.Close(context.Background(), "E001", "idle"); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	if err := client.CloseAll(context.Background(), "backend_restart"); err != nil {
		t.Fatalf("CloseAll error = %v", err)
	}
	health, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health error = %v", err)
	}
	if closeReq.UserID != "E001" || closeReq.Reason != "idle" {
		t.Fatalf("CloseRequest = %+v", closeReq)
	}
	if closeAllReq.Reason != "backend_restart" {
		t.Fatalf("CloseAllRequest = %+v", closeAllReq)
	}
	if !health.OK || !health.BrowserConnected || health.Sessions != 2 || health.MaxPages != 8 {
		t.Fatalf("Health = %+v", health)
	}
}

func TestClientMapsRunnerErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"capacity", http.StatusTooManyRequests, `{"ok":false,"error":"capacity_exhausted","message":"full"}`, ErrRunnerCapacityExhausted},
		{"bad request", http.StatusBadRequest, `{"ok":false,"error":"invalid_request"}`, ErrRunnerOpenFailed},
		{"unauthorized", http.StatusUnauthorized, `{"ok":false,"error":"unauthorized"}`, ErrRunnerOpenFailed},
		{"forbidden", http.StatusForbidden, `{"ok":false,"error":"forbidden"}`, ErrRunnerOpenFailed},
		{"not found", http.StatusNotFound, `{"ok":false,"error":"not_found"}`, ErrRunnerOpenFailed},
		{"server error", http.StatusInternalServerError, `{"ok":false,"error":"open_failed"}`, ErrRunnerUnavailable},
		{"service unavailable", http.StatusServiceUnavailable, `{"ok":false}`, ErrRunnerUnavailable},
		{"invalid response body", http.StatusOK, `not-json`, ErrRunnerUnavailable},
		{"ok false", http.StatusOK, `{"ok":false}`, ErrRunnerUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := NewClient(srv.URL, "secret", time.Second)
			err := client.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"})
			if !errors.Is(err, tt.want) {
				t.Fatalf("Open error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestClientNetworkAndTimeoutErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL, "secret", 10*time.Millisecond)
	err := client.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"})
	if !errors.Is(err, ErrRunnerUnavailable) {
		t.Fatalf("timeout error = %v, want ErrRunnerUnavailable", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v, want wrapped context.DeadlineExceeded", err)
	}

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	client = NewClient(closedURL, "secret", time.Second)
	err = client.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"})
	if !errors.Is(err, ErrRunnerUnavailable) {
		t.Fatalf("network error = %v, want ErrRunnerUnavailable", err)
	}
	if strings.Contains(err.Error(), "tok") {
		t.Fatalf("error leaked token: %v", err)
	}
}

func TestClientSessions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sessions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret-3" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"sessions":[{"userID":"E001","viewerID":"twin-E001","state":"open","openedAt":"2026-12-15T10:00:00Z"}],"count":1,"maxPages":4}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL, "secret-3", time.Second)
	sessions, err := client.Sessions(context.Background())
	if err != nil {
		t.Fatalf("Sessions error = %v", err)
	}
	if len(sessions) != 1 || sessions[0].UserID != "E001" || sessions[0].ViewerID != "twin-E001" || sessions[0].State != "open" {
		t.Fatalf("Sessions = %+v", sessions)
	}
}

func TestClientSetActive(t *testing.T) {
	var got ActiveRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/active" || r.Header.Get("Authorization") != "Bearer secret-4" {
			t.Errorf("request = %s %s auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode active: %v", err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL, "secret-4", time.Second)
	if err := client.SetActive(context.Background(), "E001", true); err != nil {
		t.Fatalf("SetActive error = %v", err)
	}
	if got.UserID != "E001" || !got.Active {
		t.Fatalf("ActiveRequest = %+v", got)
	}
}
