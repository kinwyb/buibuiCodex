package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/core/config"
)

// clientProfile 是一套管理端连接环境。
type clientProfile struct {
	Name          string `json:"name"`
	BaseURL       string `json:"base_url"`
	AdminAuthKey  string `json:"admin_auth_key,omitempty"`
	ConfigKeyFile string `json:"config_key_file,omitempty"`
}

type clientConfig struct {
	BaseURL       string          `json:"base_url,omitempty"`
	AdminAuthKey  string          `json:"admin_auth_key,omitempty"`
	ConfigKeyFile string          `json:"config_key_file,omitempty"`
	Active        string          `json:"active,omitempty"`
	Profiles      []clientProfile `json:"profiles,omitempty"`
}

func readClient(path string) (*api.Client, error) {
	client, _, err := readClientProfile(path)
	return client, err
}

func readClientProfile(path string) (*api.Client, clientProfile, error) {
	cfg, err := readClientConfig(path)
	if err != nil {
		return nil, clientProfile{}, err
	}
	profile, err := cfg.profile(cfg.Active)
	if err != nil {
		return nil, clientProfile{}, err
	}
	key, err := profile.authKey()
	if err != nil {
		return nil, clientProfile{}, fmt.Errorf("%s: %w", path, err)
	}
	client, err := api.New(profile.BaseURL, key)
	if err != nil {
		return nil, clientProfile{}, fmt.Errorf("%s: %w", path, err)
	}
	return client, profile, nil
}

func readClientConfig(path string) (clientConfig, error) {
	cfg, err := readClientConfigForEdit(path)
	if errors.Is(err, os.ErrNotExist) {
		return clientConfig{
			BaseURL:      defaultAdminBaseURL,
			AdminAuthKey: "bign82RalltcYy6Be1RQu533zogTbOMJEsZN4+Z4eS8=",
		}, nil
	}
	return cfg, err
}

func readClientConfigForEdit(path string) (clientConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return clientConfig{}, err
	}
	var cfg clientConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return clientConfig{}, fmt.Errorf("解析 %s: %w", path, err)
	}
	return cfg, nil
}

func (cfg clientConfig) profile(name string) (clientProfile, error) {
	if len(cfg.Profiles) == 0 {
		return clientProfile{
			Name:          "默认",
			BaseURL:       cfg.BaseURL,
			AdminAuthKey:  cfg.AdminAuthKey,
			ConfigKeyFile: cfg.ConfigKeyFile,
		}, nil
	}
	if strings.TrimSpace(name) == "" {
		name = cfg.Profiles[0].Name
	}
	for _, profile := range cfg.Profiles {
		if profile.Name == name {
			return profile, nil
		}
	}
	return clientProfile{}, fmt.Errorf("找不到连接环境 %q", name)
}

func (cfg clientConfig) profileNames() []string {
	names := make([]string, 0, len(cfg.Profiles))
	for _, profile := range cfg.Profiles {
		names = append(names, profile.Name)
	}
	return names
}

func (p clientProfile) authKey() ([]byte, error) {
	if strings.TrimSpace(p.AdminAuthKey) != "" {
		return decodeAdminKey(p.AdminAuthKey)
	}
	if path := strings.TrimSpace(p.ConfigKeyFile); path != "" {
		data, err := os.ReadFile(expandHome(path))
		if err != nil {
			return nil, fmt.Errorf("读取根密钥文件: %w", err)
		}
		rootKey, err := config.ParseConfigKey(string(data))
		if err != nil {
			return nil, fmt.Errorf("解析根密钥文件 %s: %w", path, err)
		}
		key, err := config.DeriveAdminAuthKey(rootKey)
		if err != nil {
			return nil, fmt.Errorf("派生管理端认证密钥: %w", err)
		}
		return key, nil
	}
	return nil, errors.New("未配置认证密钥或根密钥文件")
}

func writeClientConfig(path string, cfg clientConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("生成连接配置: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建用户数据目录: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("写入连接配置: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("设置连接配置权限: %w", err)
	}
	return nil
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}

func decodeAdminKey(value string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, fmt.Errorf("admin_auth_key 不是有效 base64: %w", err)
	}
	return key, nil
}
