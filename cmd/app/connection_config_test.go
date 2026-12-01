package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/core/config"
)

func TestProfileDerivesAdminKeyFromRootKeyFile(t *testing.T) {
	rootKey := bytes.Repeat([]byte{0x61}, 32)
	keyFile := filepath.Join(t.TempDir(), "config.key")
	if err := os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(rootKey)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), adminClientFile)
	cfg := clientConfig{
		Active: "prod",
		Profiles: []clientProfile{
			{Name: "dev", BaseURL: "http://127.0.0.1:9091", ConfigKeyFile: keyFile},
			{Name: "prod", BaseURL: "http://127.0.0.1:9092", ConfigKeyFile: keyFile},
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	profile, err := cfg.profile(cfg.Active)
	if err != nil {
		t.Fatal(err)
	}
	got, err := profile.authKey()
	if err != nil {
		t.Fatal(err)
	}
	want, err := config.DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("derived key = %x, want %x", got, want)
	}
	if _, err := readClient(path); err != nil {
		t.Fatalf("readClient: %v", err)
	}
}

func TestProfileRejectsUnknownActiveProfile(t *testing.T) {
	cfg := clientConfig{
		Active: "missing",
		Profiles: []clientProfile{
			{Name: "dev", BaseURL: "http://127.0.0.1:9091"},
		},
	}
	if _, err := cfg.profile(cfg.Active); err == nil {
		t.Fatal("profile accepted unknown active name")
	}
}

func TestConnectionSettingsSwitchesProfileAndSavesAddress(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, adminClientFile)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x62}, 32))
	initial, err := json.Marshal(clientConfig{
		Active: "dev",
		Profiles: []clientProfile{
			{Name: "dev", BaseURL: "http://127.0.0.1:9091", AdminAuthKey: key},
			{Name: "prod", BaseURL: "http://127.0.0.1:9092", AdminAuthKey: key},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	a := testApp(api.Overview{}, nil)
	a.clientPath = func() (string, error) { return path, nil }
	a.load = func(context.Context) (api.Overview, error) { return api.Overview{}, nil }
	a.openConnectionSettings()
	if a.settingsProfile != "dev" {
		t.Fatalf("active profile = %q", a.settingsProfile)
	}

	a.selectConnectionProfile("prod")
	if a.settingsProfile != "prod" || a.settingsBaseURL != "http://127.0.0.1:9092" {
		t.Fatalf("selected profile = %+v", a)
	}
	saved, err := readClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Active != "prod" {
		t.Fatalf("selection did not persist active: %q", saved.Active)
	}
	a.settingsBaseURL = "http://127.0.0.1:9192"
	a.saveConnectionSettings()
	if a.settingsErr != "" {
		t.Fatal(a.settingsErr)
	}

	saved, err = readClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Active != "prod" {
		t.Fatalf("active = %q", saved.Active)
	}
	if saved.Profiles[0].BaseURL != "http://127.0.0.1:9091" ||
		saved.Profiles[1].BaseURL != "http://127.0.0.1:9192" {
		t.Fatalf("profiles = %+v", saved.Profiles)
	}
}

func TestConnectionSettingsBlocksSwitchWithUnsavedEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), adminClientFile)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x64}, 32))
	initial, err := json.Marshal(clientConfig{
		Active: "dev",
		Profiles: []clientProfile{
			{Name: "dev", BaseURL: "http://127.0.0.1:9091", AdminAuthKey: key},
			{Name: "prod", BaseURL: "http://127.0.0.1:9092", AdminAuthKey: key},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	a := testApp(api.Overview{}, nil)
	a.clientPath = func() (string, error) { return path, nil }
	a.load = func(context.Context) (api.Overview, error) { return api.Overview{}, nil }
	a.openConnectionSettings()
	a.settingsBaseURL = "http://127.0.0.1:9191"
	a.selectConnectionProfile("prod")
	if !strings.Contains(a.settingsErr, "未保存") {
		t.Fatalf("switch error = %q", a.settingsErr)
	}
	if a.settingsProfile != "dev" {
		t.Fatalf("dirty switch changed profile to %q", a.settingsProfile)
	}
	saved, err := readClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Active != "dev" {
		t.Fatalf("dirty switch persisted active %q", saved.Active)
	}
}

func TestSidebarShowsActiveEnvironment(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	a.setActiveProfile("生产")
	tt := ui.NewTester(a.view, 1120, 760)
	if !tt.HasText("生产") {
		t.Fatalf("sidebar has no active environment: %q", tt.Texts())
	}
	title, titleOK := tt.Find("Buibui Config")
	env, envOK := tt.Find("生产")
	if !titleOK || !envOK {
		t.Fatalf("sidebar labels missing: title=%v env=%v", titleOK, envOK)
	}
	if env.X < title.X+title.W || env.X+env.W > 222 {
		t.Fatalf("environment badge overlaps title or sidebar: title=%+v env=%+v", title, env)
	}
	a.setActiveProfile("开发")
	tt.Frame()
	if tt.HasText("生产") || !tt.HasText("开发") {
		t.Fatalf("sidebar did not update environment: %q", tt.Texts())
	}
}

func TestConnectionSettingsShowsProfilesAndKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), adminClientFile)
	cfg := clientConfig{
		Active: "dev",
		Profiles: []clientProfile{
			{Name: "dev", BaseURL: "http://127.0.0.1:9091", ConfigKeyFile: "~/config.key"},
			{Name: "prod", BaseURL: "http://127.0.0.1:9092", ConfigKeyFile: "~/prod.key"},
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	a := testApp(api.Overview{}, nil)
	a.clientPath = func() (string, error) { return path, nil }
	a.openConnectionSettings()
	tt := ui.NewTester(a.view, 760, 620)
	for _, text := range []string{"连接环境", "根密钥文件", "dev", "新增环境", "删除环境"} {
		if !tt.HasText(text) {
			t.Errorf("settings dialog has no %q; texts: %q", text, tt.Texts())
		}
	}
}

func TestConnectionSettingsAddsAndDeletesProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), adminClientFile)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x63}, 32))
	initial, err := json.Marshal(clientConfig{
		BaseURL:      "http://127.0.0.1:9091",
		AdminAuthKey: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	a := testApp(api.Overview{}, nil)
	a.clientPath = func() (string, error) { return path, nil }
	a.load = func(context.Context) (api.Overview, error) { return api.Overview{}, nil }
	a.openConnectionSettings()
	if a.settingsProfile != "默认" || len(a.settingsProfiles) != 1 {
		t.Fatalf("legacy profile state = %q %v", a.settingsProfile, a.settingsProfiles)
	}

	a.settingsNewProfile = "prod"
	a.settingsBaseURL = "http://127.0.0.1:9092"
	a.settingsKeyFile = "~/prod.key"
	a.addConnectionProfile()
	if a.settingsErr != "" {
		t.Fatal(a.settingsErr)
	}
	saved, err := readClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Active != "prod" || len(saved.Profiles) != 2 {
		t.Fatalf("saved config = %+v", saved)
	}
	if saved.Profiles[0].Name != "默认" || saved.Profiles[0].BaseURL != "http://127.0.0.1:9091" {
		t.Fatalf("legacy profile was not migrated: %+v", saved.Profiles[0])
	}
	if saved.Profiles[1].ConfigKeyFile != "~/prod.key" {
		t.Fatalf("new profile key file = %q", saved.Profiles[1].ConfigKeyFile)
	}

	a.selectConnectionProfile("默认")
	a.deleteConnectionProfile()
	if a.settingsErr != "" {
		t.Fatal(a.settingsErr)
	}
	saved, err = readClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Active != "prod" || len(saved.Profiles) != 1 || saved.Profiles[0].Name != "prod" {
		t.Fatalf("config after delete = %+v", saved)
	}
}
