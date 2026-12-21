// Package db 提供会话、定时任务与配置的持久化能力。
//
// 入口是 Data：它把 IStorage（数据库连接）上的三块存储聚合到一起，
// 调用方只依赖 ISession / ITask / IConfig 三个窄接口；未配置数据库时
// 各接口退化为空实现，调用方不需要处处判空。
package db

import (
	"gorm.io/gorm"
)

// IStorage 数据库连接存储。
type IStorage interface {
	GetDB() *gorm.DB
	Close() error
}

// defaultStorage 包装一个已经打开的 *gorm.DB。
type defaultStorage struct {
	db *gorm.DB
}

func (s *defaultStorage) GetDB() *gorm.DB { return s.db }

func (s *defaultStorage) Close() error {
	if s.db == nil {
		return nil
	}
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// Data 汇总三块存储的入口。
//
// 有数据库连接时创建真实存储并自动建表；没有连接时全部使用空实现，
// 保证上层（如 agent 会话扩展）在无库环境下也能直接调用。
type Data struct {
	storage IStorage
	session ISession
	task    ITask
	config  IConfig
}

// NewData 基于给定存储创建数据入口；storage 可以为 nil。
func NewData(storage IStorage) *Data {
	ret := &Data{storage: storage}
	var gdb *gorm.DB
	if storage != nil {
		gdb = storage.GetDB()
	}
	if gdb == nil {
		ret.session = noopSessionStorage{}
		ret.task = noopTaskStorage{}
		ret.config = noopConfigStorage{}
		return ret
	}

	ret.session = newSessionStorage(gdb)
	ret.task = newTaskStorage(gdb)
	ret.config = newConfigStorage(gdb)
	ret.session.Init()
	ret.task.Init()
	ret.config.Init()
	return ret
}

// Session 返回会话存储。
func (d *Data) Session() ISession { return d.session }

// Task 返回定时任务存储。
func (d *Data) Task() ITask { return d.task }

// Config 返回配置版本与配置表存储。
func (d *Data) Config() IConfig { return d.config }

// Close 关闭底层数据库连接；多次调用或空存储均安全。
func (d *Data) Close() {
	if d != nil && d.storage != nil {
		_ = d.storage.Close()
	}
}
