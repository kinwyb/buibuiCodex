package edp

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestTokenCacheReplacesUserMap(t *testing.T) {
	cache, err := NewTokenCache(filepath.Join(t.TempDir(), "token.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cache.SetUserMap(map[string]string{"wx-1": "Emp002"})
	if got := cache.userConvert("wx-1"); got != "Emp002" {
		t.Fatalf("userConvert() = %q, want Emp002", got)
	}
	cache.SetUserMap(nil)
	if got := cache.userConvert("wx-1"); got != "wx-1" {
		t.Fatalf("userConvert() after clear = %q, want wx-1", got)
	}
}

func TestGetTokenAppliesUserMapOnlyWhenRequested(t *testing.T) {
	var usernames []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		usernames = append(usernames, r.URL.Query().Get("username"))
		_, _ = w.Write([]byte(`{"code":0,"data":"token-1"}`))
	}))
	defer server.Close()
	NewAPIClient(server.URL)

	if _, err := NewTokenCache(filepath.Join(t.TempDir(), "token.json"), map[string]string{"007928": "000000"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tokenCacheMu.Lock()
		tokenCache = nil
		tokenCacheMu.Unlock()
	})

	if _, err := GetToken("007928", false); err != nil {
		t.Fatal(err)
	}
	if _, err := GetToken("007928", true); err != nil {
		t.Fatal(err)
	}
	want := []string{"007928", "000000"}
	if len(usernames) != len(want) || usernames[0] != want[0] || usernames[1] != want[1] {
		t.Fatalf("login usernames = %v, want %v", usernames, want)
	}
}
