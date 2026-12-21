package channel

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/channel/base"
)

// IFactory Channel 工厂接口
// 每种 Channel 类型实现此接口，在 init() 中注册到全局注册表
type IFactory interface {
	// TypeName 返回 Channel 类型标识
	TypeName() base.TypeName

	// CreateFromConfig 从 ChannelsConfig 创建 Channel 实例
	// 工厂从 cfg 中提取自己需要的字段进行解析
	// common: 公共参数（MessageBus 等）
	// 返回: Channel 实例列表（支持多账号），未启用时返回 nil
	CreateFromConfig(ctx context.Context, cfg *ChannelsConfig, common *base.CommonConfig) ([]base.IChannel, error)
}

// globalRegistry 全局 Channel 工厂注册表
var globalRegistry = make(map[base.TypeName]IFactory)
var globalRegistryLock sync.RWMutex

// RegisterFactory 注册 Channel 工厂
// 在各 Channel 包的 init() 函数中调用
func RegisterFactory(factory IFactory) {
	globalRegistryLock.Lock()
	defer globalRegistryLock.Unlock()
	typeKey := factory.TypeName()
	if _, exists := globalRegistry[typeKey]; exists {
		// 已存在则警告但不阻止注册（允许覆盖）
		slog.Warn(fmt.Sprintf("warning: channel factory '%s' already registered, overwriting", typeKey))
	}
	globalRegistry[typeKey] = factory
}

// GetFactory 获取指定类型的工厂
func GetFactory(typeKey base.TypeName) (IFactory, bool) {
	factory, ok := globalRegistry[typeKey]
	return factory, ok
}

// ListFactories 列出所有已注册的工厂类型
func ListFactories() []base.TypeName {
	var list []base.TypeName
	for typeName, _ := range globalRegistry {
		list = append(list, typeName)
	}
	return list
}
