package files

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// PathMapper 处理容器路径与宿主机路径之间的双向转换。
// 在 Docker 运行场景下，应用内部使用的路径（容器路径）与 LLM/外部系统看到的路径（宿主机路径）不同，
// 需要通过 volume 挂载关系进行映射。
//
// 非 Docker 场景下不配置映射，所有路径原样透传。
type PathMapper struct {
	mappings []pathMapping
}

type pathMapping struct {
	host      string // 宿主机路径（已 Clean）
	container string // 容器路径（已 Clean）
}

// PathMapConfig 路径映射配置
type PathMapConfig struct {
	// Mappings 定义宿主机路径到容器路径的映射关系。
	Mappings []PathMapping `json:"mappings,omitempty"`
}

// PathMapping 单条路径映射
type PathMapping struct {
	Host      string `json:"host"`      // 宿主机上的实际路径
	Container string `json:"container"` // 容器内的挂载路径
}

// NewPathMapper 创建 PathMapper。
// 如果 cfg 为 nil 或 Mappings 为空，则所有路径原样透传（非 Docker 模式）。
func NewPathMapper(cfg *PathMapConfig) *PathMapper {
	pm := &PathMapper{}
	if cfg == nil {
		return pm
	}
	for _, m := range cfg.Mappings {
		if m.Host == "" || m.Container == "" {
			continue
		}
		pm.mappings = append(pm.mappings, pathMapping{
			host:      filepath.Clean(m.Host),
			container: filepath.Clean(m.Container),
		})
	}
	return pm
}

// ToContainer 将宿主机路径转换为容器路径。
// 如果路径不匹配任何映射规则，原样返回。
func (pm *PathMapper) ToContainer(hostPath string) string {
	if pm == nil || len(pm.mappings) == 0 || strings.HasPrefix(hostPath, "http") {
		return hostPath
	}
	cleaned := filepath.Clean(hostPath)
	for _, m := range pm.mappings {
		if after, ok := strings.CutPrefix(cleaned, m.host); ok {
			return filepath.Join(m.container, after)
		}
	}
	return hostPath
}

// MoveFileToContainer 将宿主机中的文件移动到容器路径中,返回容器路径
func (pm *PathMapper) MoveFileToContainer(hostPath string, containerPath string) string {
	if pm == nil || len(pm.mappings) == 0 || strings.HasPrefix(hostPath, "http") {
		return hostPath
	}
	var distDir string
	for _, m := range pm.mappings {
		if m.container == containerPath {
			distDir = m.host
		}
	}
	if distDir == "" {
		distDir = pm.mappings[0].host
	}
	newPath, err := moveFileToDir(hostPath, distDir)
	if err != nil {
		return hostPath
	}
	cleaned := filepath.Clean(newPath)
	for _, m := range pm.mappings {
		if after, ok := strings.CutPrefix(cleaned, m.host); ok {
			return filepath.Join(m.container, after)
		}
	}
	return newPath
}

// ToHost 将容器路径转换为宿主机路径。
// 如果路径不匹配任何映射规则，原样返回。
func (pm *PathMapper) ToHost(containerPath string) string {
	if pm == nil || len(pm.mappings) == 0 || strings.HasPrefix(containerPath, "http") {
		return containerPath
	}
	cleaned := filepath.Clean(containerPath)
	for _, m := range pm.mappings {
		if after, ok := strings.CutPrefix(cleaned, m.container); ok {
			return filepath.Join(m.host, after)
		}
	}
	return containerPath
}

// IsNoop 是否为空映射（非 Docker 模式）
func (pm *PathMapper) IsNoop() bool {
	return pm == nil || len(pm.mappings) == 0
}

// Mappings 返回映射关系的副本，按配置顺序。
func (pm *PathMapper) Mappings() []PathMapping {
	if pm == nil {
		return nil
	}
	out := make([]PathMapping, 0, len(pm.mappings))
	for _, m := range pm.mappings {
		out = append(out, PathMapping{Host: m.host, Container: m.container})
	}
	return out
}

// moveFileToDir 将指定文件移动到目标文件夹中，保持文件名不变
func moveFileToDir(srcFile, dstDir string) (string, error) {
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return "", fmt.Errorf("创建目标文件夹失败: %w", err)
	}
	fileName := filepath.Base(srcFile)
	dstFile := filepath.Join(dstDir, fileName)
	// 优先使用 os.Rename（同磁盘/分区下极快）
	if err := os.Rename(srcFile, dstFile); err == nil {
		return dstFile, nil
	}
	// 跨磁盘/跨分区时降级为“复制后删除”
	if err := moveFileCrossDevice(srcFile, dstFile); err != nil {
		return "", err
	}
	return dstFile, nil
}

func moveFileCrossDevice(src, dst string) error {
	sf, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开源文件失败: %w", err)
	}
	df, err := os.Create(dst)
	if err != nil {
		sf.Close()
		return fmt.Errorf("创建目标文件失败: %w", err)
	}
	_, copyErr := io.Copy(df, sf)
	sf.Close()
	syncErr := df.Sync()
	df.Close()
	if copyErr != nil {
		return fmt.Errorf("拷贝文件失败: %w", copyErr)
	}
	if syncErr != nil {
		return fmt.Errorf("刷盘失败: %w", syncErr)
	}
	if err := os.Remove(src); err != nil {
		return fmt.Errorf("删除原文件失败: %w", err)
	}
	return nil
}
