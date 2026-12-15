package twinrunner

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

func TestViewerIDNormalAndBoundary(t *testing.T) {
	if got := ViewerID("E001"); got != "twin-E001" {
		t.Fatalf("ViewerID(E001) = %q, want twin-E001", got)
	}

	userID := strings.Repeat("a", 59)
	if got := ViewerID(userID); got != "twin-"+userID {
		t.Fatalf("59-char ViewerID = %q, want direct twin value", got)
	}
	if len(ViewerID(userID)) != 64 {
		t.Fatalf("59-char ViewerID length = %d, want 64", len(ViewerID(userID)))
	}
}

func TestViewerIDLongUsesSHA256Prefix(t *testing.T) {
	validPattern := regexp.MustCompile(`^[a-z0-9-]+$`)
	for _, length := range []int{60, 64} {
		userID := strings.Repeat("A1-", length)[:length]
		sum := sha256.Sum256([]byte(userID))
		want := "twin-" + hex.EncodeToString(sum[:])[:16]
		got := ViewerID(userID)
		if got != want {
			t.Fatalf("ViewerID(%d chars) = %q, want %q", length, got, want)
		}
		if len(got) != 21 || !validPattern.MatchString(got) {
			t.Fatalf("ViewerID(%d chars) = %q, invalid length/charset", length, got)
		}
	}
}
