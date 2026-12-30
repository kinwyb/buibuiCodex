package twinrunner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestServerRunnerOpenInjectsToken(t *testing.T) {
	var got OpenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/open" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	runner := NewServerRunner(
		NewClient(srv.URL, "secret", time.Second),
		TokenProviderFunc(func(_ context.Context, userID string) (string, error) {
			if userID != "E001" {
				t.Errorf("token userID = %q", userID)
			}
			return " token-1 ", nil
		}),
	)
	if err := runner.Open(context.Background(), "E001", "action"); err != nil {
		t.Fatalf("Open error = %v", err)
	}
	if got.UserID != "E001" || got.Token != "token-1" || got.Mode != "action" {
		t.Fatalf("OpenRequest = %+v", got)
	}
}

func TestServerRunnerOpenTokenUnavailable(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	t.Cleanup(srv.Close)

	tokenErr := errors.New("edp login failed")
	runner := NewServerRunner(
		NewClient(srv.URL, "secret", time.Second),
		TokenProviderFunc(func(context.Context, string) (string, error) {
			return "", tokenErr
		}),
	)
	err := runner.Open(context.Background(), "E001", "read")
	if !errors.Is(err, ErrTokenUnavailable) || !errors.Is(err, tokenErr) {
		t.Fatalf("Open error = %v, want wrapped ErrTokenUnavailable", err)
	}

	empty := NewServerRunner(
		NewClient(srv.URL, "secret", time.Second),
		TokenProviderFunc(func(context.Context, string) (string, error) { return "  ", nil }),
	)
	if err := empty.Open(context.Background(), "E001", "read"); !errors.Is(err, ErrTokenUnavailable) {
		t.Fatalf("empty token error = %v, want ErrTokenUnavailable", err)
	}
	if called {
		t.Fatal("token 不可用时不应请求 twin-runner")
	}
}

func TestServerRunnerSessionsFiltersUser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sessions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"sessions":[{"userID":"E001","viewerID":"twin-E001","state":"open"},{"userID":"E002","viewerID":"twin-E002","state":"open"}]}`))
	}))
	t.Cleanup(srv.Close)

	runner := NewServerRunner(NewClient(srv.URL, "secret", time.Second), nil)
	sessions, err := runner.Sessions(context.Background(), "E001")
	if err != nil {
		t.Fatalf("Sessions error = %v", err)
	}
	if len(sessions) != 1 || sessions[0].UserID != "E001" || sessions[0].ViewerID != "twin-E001" {
		t.Fatalf("Sessions = %+v", sessions)
	}
}

func TestServerRunnerSetActive(t *testing.T) {
	var got ActiveRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/active" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode active: %v", err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	runner := NewServerRunner(NewClient(srv.URL, "secret", time.Second), nil)
	if err := runner.SetActive(context.Background(), "E001", true); err != nil {
		t.Fatalf("SetActive error = %v", err)
	}
	if got.UserID != "E001" || !got.Active {
		t.Fatalf("ActiveRequest = %+v", got)
	}
}

func TestServerRunnerAvailabilityAndLocalAgent(t *testing.T) {
	if (&ServerRunner{}).Available("E001") {
		t.Fatal("未配置 client 的 ServerRunner 不应可用")
	}
	var nilRunner *ServerRunner
	if nilRunner.Available("E001") {
		t.Fatal("nil ServerRunner 不应可用")
	}
	runner := NewServerRunner(NewClient("http://127.0.0.1:1", "secret", time.Second), nil)
	if !runner.Available("E001") {
		t.Fatal("已配置 client 的 ServerRunner 应可用")
	}
	if runner.LocalAgentID("E001") != "" {
		t.Fatal("服务端 runner 不应提供本机 agent")
	}
}
