package config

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

func (c *BootstrapConfig) setDefaults() {
	if c.RuntimeConfigSource == "" {
		c.RuntimeConfigSource = RuntimeConfigSourceFile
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
	return nil
}
