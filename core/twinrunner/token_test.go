package twinrunner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/kinwyb/buibuiCodex/mcp/edp"
)

func TestEDPTokenProviderSkipsUserMap(t *testing.T) {
	var username string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username = r.URL.Query().Get("username")
		_, _ = w.Write([]byte(`{"code":0,"data":"token-1"}`))
	}))
	defer server.Close()
	edp.NewAPIClient(server.URL)

	if _, err := edp.NewTokenCache(filepath.Join(t.TempDir(), "token.json"), map[string]string{"007928": "000000"}); err != nil {
		t.Fatal(err)
	}
	cleanupPath := filepath.Join(t.TempDir(), "token.json")
	t.Cleanup(func() {
		_, _ = edp.NewTokenCache(cleanupPath, nil)
	})

	token, err := EDPTokenProvider().Token(context.Background(), "007928")
	if err != nil {
		t.Fatal(err)
	}
	if token != "token-1" {
		t.Fatalf("token = %q", token)
	}
	if username != "007928" {
		t.Fatalf("login username = %q, want 007928（数字分身不走 mcp 用户映射）", username)
	}
}
