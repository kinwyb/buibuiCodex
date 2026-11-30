package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"
)

func TestLoadConfigKey(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	encoded := base64.StdEncoding.EncodeToString(key)
	loaded, err := LoadConfigKey(func(name string) string {
		if name != ConfigKeyEnv {
			t.Fatalf("unexpected env key %q", name)
		}
		return encoded
	})
	if err != nil {
		t.Fatalf("LoadConfigKey() error = %v", err)
	}
	if !bytes.Equal(loaded, key) {
		t.Fatalf("loaded key = %x, want %x", loaded, key)
	}

	if _, err := LoadConfigKey(func(string) string { return "" }); !errors.Is(err, ErrConfigKeyMissing) {
		t.Fatalf("missing key error = %v, want ErrConfigKeyMissing", err)
	}
	if _, err := ParseConfigKey("not-base64"); !errors.Is(err, ErrConfigKeyInvalid) {
		t.Fatalf("invalid base64 error = %v, want ErrConfigKeyInvalid", err)
	}
	if _, err := ParseConfigKey(base64.StdEncoding.EncodeToString([]byte("short"))); !errors.Is(err, ErrConfigKeyInvalid) {
		t.Fatalf("short key error = %v, want ErrConfigKeyInvalid", err)
	}
}

func TestDeriveAdminAuthKeyIsStable(t *testing.T) {
	rootKey := bytes.Repeat([]byte{0x24}, 32)
	first, err := DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatalf("DeriveAdminAuthKey() error = %v", err)
	}
	second, err := DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatalf("DeriveAdminAuthKey(second) error = %v", err)
	}
	if len(first) != 32 {
		t.Fatalf("derived key length = %d, want 32", len(first))
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("derived keys are not stable: %x != %x", first, second)
	}
	if bytes.Equal(first, rootKey) {
		t.Fatal("derived auth key must differ from config root key")
	}
	if EncodeAdminAuthKey(first) == "" {
		t.Fatal("EncodeAdminAuthKey() returned empty string")
	}
}
