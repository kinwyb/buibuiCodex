package db

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
)

// nilDBStorage 模拟已创建存储但尚未连接数据库的场景。
type nilDBStorage struct{}

func (nilDBStorage) GetDB() *gorm.DB { return nil }
func (nilDBStorage) Close() error    { return nil }

func TestNewDataFallsBackToNoopStores(t *testing.T) {
	for _, storage := range []IStorage{nil, nilDBStorage{}} {
		data := NewData(storage)
		if data.Session() == nil || data.Task() == nil || data.Config() == nil {
			t.Fatal("没有数据库时应退化为空实现，而不是返回 nil")
		}
		ctx := context.Background()
		data.Session().Init()
		if data.Session().SessionQueryByID(ctx, "s-1") != nil {
			t.Fatal("空实现查询应返回 nil")
		}
		if err := data.Session().RequestSave(ctx, "s-1", "r-1", "问题", "codex", "", "", ""); err != nil {
			t.Fatalf("空实现写入不应报错: %v", err)
		}
		if tasks, err := data.Task().Load(ctx); err != nil || tasks != nil {
			t.Fatalf("空实现任务加载应返回空结果: %v %v", tasks, err)
		}
		if _, err := data.Config().GetActive(ctx); !errors.Is(err, ErrConfigStoreUnavailable) {
			t.Fatalf("空实现配置存储应返回 ErrConfigStoreUnavailable，实际 %v", err)
		}
		data.Close()
	}
}
