package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/db"
)

func TestConfigctlImportActivateExport(t *testing.T) {
	workspace := t.TempDir()
	configPath := writeCLIConfig(t, workspace)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x31}, 32))
	getenv := func(name string) string {
		if name == config.ConfigKeyEnv {
			return key
		}
		return ""
	}

	var stdout, stderr bytes.Buffer
	if err := run([]string{
		"validate",
		"--file", configPath,
	}, &stdout, &stderr, nil); err != nil {
		t.Fatalf("validate error = %v, stderr = %s", err, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "ok" {
		t.Fatalf("validate output = %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{
		"import",
		"--file", configPath,
		"--note", "cli import",
	}, &stdout, &stderr, getenv); err != nil {
		t.Fatalf("import error = %v, stderr = %s", err, stderr.String())
	}
	var revisionID uint64
	if _, err := fmt.Sscanf(stdout.String(), "revision=%d", &revisionID); err != nil {
		t.Fatalf("import output = %q, error = %v", stdout.String(), err)
	}
	if revisionID == 0 {
		t.Fatal("import returned revision 0")
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{
		"activate",
		"--revision", fmt.Sprint(revisionID),
		"--config", configPath,
		"--note", "cli activate",
	}, &stdout, &stderr, getenv); err != nil {
		t.Fatalf("activate error = %v, stderr = %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "revision=") {
		t.Fatalf("activate output = %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{
		"export",
		"--config", configPath,
	}, &stdout, &stderr, getenv); err != nil {
		t.Fatalf("export error = %v, stderr = %s", err, stderr.String())
	}
	if strings.Contains(stdout.String(), "sk-cli-secret") ||
		strings.Contains(stdout.String(), "runner-cli-secret") {
		t.Fatalf("export leaked secret: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), `"twin_runner"`) ||
		!strings.Contains(stdout.String(), config.RedactedSecret) {
		t.Fatalf("export did not show redaction placeholder: %s", stdout.String())
	}

	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "buibui.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	defer data.Close()
	revision, err := data.Config().GetRevision(t.Context(), revisionID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(revision.Payload, "v1:") ||
		strings.Contains(revision.Payload, "sk-cli-secret") ||
		strings.Contains(revision.Payload, "runner-cli-secret") {
		t.Fatalf("stored payload is not encrypted: %q", revision.Payload)
	}
}

func TestConfigctlValidateReportsFieldPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "buibui.json")
	if err := os.WriteFile(path, []byte(`{
		"providers": {
			"openai": {"provider": "openai", "default_model": "gpt-5"}
		},
		"agents": [{"name": "main", "provider": "openai"}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err := run([]string{"validate", "--file", path}, &stdout, &stderr, nil)
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("validate error = %v, want workspace field path", err)
	}
}

func TestConfigctlRequiresConfigKey(t *testing.T) {
	workspace := t.TempDir()
	configPath := writeCLIConfig(t, workspace)
	var stdout, stderr bytes.Buffer
	err := run([]string{
		"import",
		"--file", configPath,
	}, &stdout, &stderr, func(string) string { return "" })
	if !errors.Is(err, config.ErrConfigKeyMissing) {
		t.Fatalf("import error = %v, want ErrConfigKeyMissing", err)
	}
	stdout.Reset()
	stderr.Reset()
	err = run([]string{
		"export",
		"--config", configPath,
	}, &stdout, &stderr, func(string) string { return "" })
	if !errors.Is(err, config.ErrConfigKeyMissing) {
		t.Fatalf("export error = %v, want ErrConfigKeyMissing", err)
	}
}

func TestConfigctlDeriveAuthKeyIsStable(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x52}, 32))
	getenv := func(name string) string {
		if name == config.ConfigKeyEnv {
			return key
		}
		return ""
	}
	var first, second, stderr bytes.Buffer
	if err := run([]string{"derive-auth-key"}, &first, &stderr, getenv); err != nil {
		t.Fatalf("derive-auth-key error = %v", err)
	}
	if err := run([]string{"derive-auth-key"}, &second, &stderr, getenv); err != nil {
		t.Fatalf("derive-auth-key(second) error = %v", err)
	}
	if first.String() == "" || first.String() != second.String() {
		t.Fatalf("derived key is not stable: %q != %q", first.String(), second.String())
	}
}

func writeCLIConfig(t *testing.T, workspace string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "buibui.json")
	content := fmt.Sprintf(`{
		"workspace": %q,
		"providers": {
			"openai": {
				"provider": "openai",
				"api_key": "sk-cli-secret",
				"default_model": "gpt-5"
			}
		},
		"agents": [{
			"name": "main",
			"provider": "openai"
		}],
		"twin_runner": {
			"enabled": true,
			"base_url": "http://127.0.0.1:8770",
			"secret": "runner-cli-secret",
			"ready_timeout_seconds": 10,
			"idle_close_minutes": 10,
			"request_timeout_seconds": 15
		}
	}`, workspace)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
