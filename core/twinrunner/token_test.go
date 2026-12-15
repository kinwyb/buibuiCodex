package twinrunner

import (
	"context"
	"errors"
	"testing"
)

func TestEDPTokenProviderUsesGetterUserID(t *testing.T) {
	var gotUserID string
	provider := edpTokenProvider(func(userID string) (string, error) {
		gotUserID = userID
		return "token-" + userID, nil
	})
	token, err := provider.Token(context.Background(), "E001")
	if err != nil {
		t.Fatalf("Token error = %v", err)
	}
	if gotUserID != "E001" || token != "token-E001" {
		t.Fatalf("userID=%q token=%q", gotUserID, token)
	}
}

func TestEDPTokenProviderPropagatesError(t *testing.T) {
	want := errors.New("edp down")
	provider := edpTokenProvider(func(string) (string, error) {
		return "", want
	})
	if _, err := provider.Token(context.Background(), "E001"); !errors.Is(err, want) {
		t.Fatalf("Token error = %v, want %v", err, want)
	}
}
