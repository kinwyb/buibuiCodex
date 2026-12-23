// Package credentials 保存本机 app 的登录凭证（服务端地址 / 用户 / token）。
//
// 当前实现为 0600 权限的本地 JSON 文件（用户配置目录），便于开发期联调；
// 生产环境建议替换为系统钥匙串实现，Store 接口保持不变。
package credentials

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// ErrNotFound 本地没有已保存的凭证。
var ErrNotFound = errors.New("credentials: not found")

// Credential 登录凭证。
type Credential struct {
	BaseURL   string `json:"baseURL"`
	UserID    string `json:"userID"`
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

// Store 凭证读写接口。
type Store interface {
	Load() (Credential, error)
	Save(Credential) error
	Clear() error
}

// FileStore 以本地 JSON 文件保存凭证。
type FileStore struct {
	path string
}

// NewFileStore 创建文件凭证存储。
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// DefaultPath 默认凭证路径：<用户配置目录>/buibui-local-agent/credentials.json。
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "buibui-local-agent", "credentials.json"), nil
}

// Load 读取凭证；不存在时返回 ErrNotFound。
func (s *FileStore) Load() (Credential, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credential{}, ErrNotFound
		}
		return Credential{}, err
	}
	var cred Credential
	if err := json.Unmarshal(raw, &cred); err != nil {
		return Credential{}, err
	}
	return cred, nil
}

// Save 写入凭证：目录 0700、文件 0600，使用临时文件 + rename 避免半截写入。
func (s *FileStore) Save(cred Credential) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Clear 删除已保存的凭证；不存在视为成功。
func (s *FileStore) Clear() error {
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
