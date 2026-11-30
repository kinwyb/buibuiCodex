package config

import (
	"net"
	"strconv"
)

const (
	RuntimeConfigSourceFile = "file"
	RuntimeConfigSourceDB   = "db"
)

// BootstrapConfig 是连接数据库和初始化日志所需的启动配置。
type BootstrapConfig struct {
	DataBase            *DBConfig       `json:"database"`
	Workspace           string          `json:"workspace"`
	Log                 *LogConfig      `json:"log"`
	AdminAPI            *AdminAPIConfig `json:"admin_api"`
	RuntimeConfigSource string          `json:"runtime_config_source"`
}

type AdminAPIConfig struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
}

func (c *AdminAPIConfig) Address() string {
	host := c.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := c.Port
	if port <= 0 {
		port = 9091
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (c *BootstrapConfig) setDefaults() {
	if c.RuntimeConfigSource == "" {
		c.RuntimeConfigSource = RuntimeConfigSourceFile
	}
	if c.AdminAPI != nil {
		if c.AdminAPI.Host == "" {
			c.AdminAPI.Host = "127.0.0.1"
		}
		if c.AdminAPI.Port <= 0 {
			c.AdminAPI.Port = 9091
		}
	}
}

func (c *BootstrapConfig) Validate() error {
	if c.Workspace == "" {
		return newValidationError("workspace", "workspace is required")
	}
	switch c.RuntimeConfigSource {
	case RuntimeConfigSourceFile, RuntimeConfigSourceDB:
	default:
		return newValidationError(
			"runtime_config_source",
			"must be %q or %q",
			RuntimeConfigSourceFile,
			RuntimeConfigSourceDB,
		)
	}
	if c.AdminAPI != nil && c.AdminAPI.Enabled && c.AdminAPI.Port > 65535 {
		return newValidationError("admin_api.port", "port must be between 1 and 65535")
	}
	return nil
}
