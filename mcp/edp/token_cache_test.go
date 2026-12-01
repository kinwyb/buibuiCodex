package edp

import (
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
