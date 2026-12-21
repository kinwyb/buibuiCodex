package db

import (
	"context"
	"time"
)

// 未配置数据库时使用的空实现：读返回空结果，写为 no-op，让上层无需判空。

type noopSessionStorage struct{}

func (noopSessionStorage) Init() {}

func (noopSessionStorage) SessionSave(context.Context, *Session) error { return nil }
func (noopSessionStorage) SessionQueryByID(context.Context, string) *Session {
	return nil
}
func (noopSessionStorage) SessionSearch(context.Context, SessionSearchQuery) ([]Session, error) {
	return nil, nil
}
func (noopSessionStorage) SessionChannels(context.Context) ([]string, error) { return nil, nil }

func (noopSessionStorage) ThreadQueryByID(context.Context, string) *SessionThread { return nil }
func (noopSessionStorage) ThreadSave(context.Context, *SessionThread) error       { return nil }
func (noopSessionStorage) ThreadDelete(context.Context, string, string) error     { return nil }
func (noopSessionStorage) LastThread(context.Context, string, string) *SessionThread {
	return nil
}
func (noopSessionStorage) ThreadList(context.Context, string) ([]SessionThread, error) {
	return nil, nil
}
func (noopSessionStorage) ThreadPage(context.Context, ThreadQuery) ([]SessionThread, error) {
	return nil, nil
}
func (noopSessionStorage) ThreadSummaries(context.Context, []string) (map[string]ThreadSummary, error) {
	return nil, nil
}
func (noopSessionStorage) ThreadTokenUsage(context.Context, string, TokenUsage) error { return nil }

func (noopSessionStorage) RequestSave(context.Context, string, string, string, string, string, string, string) error {
	return nil
}
func (noopSessionStorage) TurnSave(context.Context, *SessionTurn) error { return nil }
func (noopSessionStorage) TurnQueryByID(context.Context, string) *SessionTurn {
	return nil
}
func (noopSessionStorage) TurnList(context.Context, TurnQuery) ([]SessionTurn, error) {
	return nil, nil
}
func (noopSessionStorage) TurnListRecoverableByAgent(context.Context, string, time.Time, int) ([]SessionTurn, error) {
	return nil, nil
}
func (noopSessionStorage) TurnRecoveryUpdate(context.Context, string, string, string, string, int) error {
	return nil
}
func (noopSessionStorage) TurnTokenUsage(context.Context, string, TokenUsage, int64) error {
	return nil
}

func (noopSessionStorage) TurnEventSave(context.Context, *TurnEvent) error   { return nil }
func (noopSessionStorage) TurnEventUpsert(context.Context, *TurnEvent) error { return nil }
func (noopSessionStorage) TurnEventList(context.Context, TurnEventQuery) ([]TurnEvent, error) {
	return nil, nil
}
func (noopSessionStorage) TurnEventOpenTurns(context.Context, time.Time, int) ([]TurnEventOpenTurn, error) {
	return nil, nil
}
func (noopSessionStorage) TurnEventDeleteByMethods(context.Context, string, []string) error {
	return nil
}
func (noopSessionStorage) TurnEventDeleteByRun(context.Context, string, []string) error {
	return nil
}

type noopTaskStorage struct{}

func (noopTaskStorage) Init() {}
func (noopTaskStorage) Load(context.Context) (map[string]*Task, error) {
	return nil, nil
}
func (noopTaskStorage) TaskQueryBySessionID(context.Context, string) ([]*Task, error) {
	return nil, nil
}
func (noopTaskStorage) Save(context.Context, *Task) error    { return nil }
func (noopTaskStorage) Delete(context.Context, string) error { return nil }
func (noopTaskStorage) QueryByID(context.Context, string) (*Task, error) {
	return nil, nil
}

type noopConfigStorage struct{}

func (noopConfigStorage) Init() {}
func (noopConfigStorage) CreateRevision(context.Context, *ConfigRevision, string, string, string) error {
	return ErrConfigStoreUnavailable
}
func (noopConfigStorage) GetRevision(context.Context, uint64) (*ConfigRevision, error) {
	return nil, ErrConfigStoreUnavailable
}
func (noopConfigStorage) ListRevisions(context.Context) ([]ConfigRevision, error) {
	return nil, ErrConfigStoreUnavailable
}
func (noopConfigStorage) GetActive(context.Context) (*ConfigActive, error) {
	return nil, ErrConfigStoreUnavailable
}
func (noopConfigStorage) Activate(context.Context, uint64, string, string) (uint64, error) {
	return 0, ErrConfigStoreUnavailable
}
func (noopConfigStorage) ActivateIfActive(context.Context, uint64, uint64, string, string) (uint64, error) {
	return 0, ErrConfigStoreUnavailable
}
func (noopConfigStorage) ListAudit(context.Context, uint64) ([]ConfigAudit, error) {
	return nil, ErrConfigStoreUnavailable
}

var (
	_ ISession         = noopSessionStorage{}
	_ ITask            = noopTaskStorage{}
	_ IConfig          = noopConfigStorage{}
	_ IConfigActivator = noopConfigStorage{}
)
