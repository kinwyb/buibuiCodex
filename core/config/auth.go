package config

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	ConfigKeyEnv  = "BUIBUI_CONFIG_KEY"
	AdminAuthSalt = "buibui-config-v1"
	AdminAuthInfo = "admin-api-auth"
)

var (
	ErrConfigKeyMissing = errors.New("config encryption key is missing")
	ErrConfigKeyInvalid = errors.New("config encryption key is invalid")
)

// LoadConfigKey 从环境变量读取 base64 编码的 32 字节配置根密钥。
func LoadConfigKey(getenv func(string) string) ([]byte, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	value := getenv(ConfigKeyEnv)
	if strings.TrimSpace(value) == "" {
		return nil, fmt.Errorf("%w: %s", ErrConfigKeyMissing, ConfigKeyEnv)
	}
	return ParseConfigKey(value)
}

func ParseConfigKey(encoded string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfigKeyInvalid, err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: decoded length is %d, expected 32", ErrConfigKeyInvalid, len(key))
	}
	return key, nil
}

// DeriveAdminAuthKey 从配置根密钥派生只用于管理请求认证的子密钥。
func DeriveAdminAuthKey(configKey []byte) ([]byte, error) {
	if len(configKey) != 32 {
		return nil, fmt.Errorf("%w: length is %d, expected 32", ErrConfigKeyInvalid, len(configKey))
	}
	key, err := hkdf.Key(
		sha256.New,
		configKey,
		[]byte(AdminAuthSalt),
		AdminAuthInfo,
		32,
	)
	if err != nil {
		return nil, fmt.Errorf("derive admin auth key: %w", err)
	}
	return key, nil
}

func EncodeAdminAuthKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}
