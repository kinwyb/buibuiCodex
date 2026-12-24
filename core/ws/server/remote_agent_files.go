package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/kinwyb/buibuiCodex/core/ws/filestore"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// remoteAgentFileView 把本机 agent 的工作区文件能力适配成 files.AgentFileView。
// 只支持只读浏览；写入由 agentfiles.go 的类型断言拒绝并返回 501。
type remoteAgentFileView struct {
	ctx     context.Context
	hub     RemoteFileHub
	store   *filestore.Store
	userID  string
	agentID string
	roots   []files.Root
}

func (v *remoteAgentFileView) Roots() []files.Root {
	if len(v.roots) > 0 {
		return v.roots
	}
	roots, _, _ := v.hub.AgentFileList(v.ctx, v.userID, v.agentID, "")
	if len(roots) > 0 {
		v.roots = roots
	}
	return v.roots
}

func (v *remoteAgentFileView) List(containerPath string) ([]files.Entry, error) {
	roots, items, err := v.hub.AgentFileList(v.ctx, v.userID, v.agentID, containerPath)
	if err != nil {
		return nil, err
	}
	v.roots = roots
	return items, nil
}

func (v *remoteAgentFileView) Stat(containerPath string) (files.Entry, error) {
	return v.hub.AgentFileStat(v.ctx, v.userID, v.agentID, containerPath)
}

func (v *remoteAgentFileView) Open(containerPath string) (io.ReadSeekCloser, files.Entry, error) {
	entry, fileID, err := v.hub.AgentFileRead(v.ctx, v.userID, v.agentID, containerPath)
	if err != nil {
		return nil, files.Entry{}, err
	}
	if fileID == "" {
		return &emptyReadSeekCloser{Reader: bytes.NewReader(nil)}, entry, nil
	}
	item, err := v.store.GetOwned(fileID, v.userID)
	if err != nil {
		switch {
		case errors.Is(err, filestore.ErrNotFound):
			return nil, files.Entry{}, files.ErrNotFound
		case errors.Is(err, filestore.ErrForbidden):
			return nil, files.Entry{}, files.ErrOutOfScope
		default:
			return nil, files.Entry{}, err
		}
	}
	file, err := os.Open(item.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, files.Entry{}, files.ErrNotFound
		}
		return nil, files.Entry{}, err
	}
	return &cleanupReadSeekCloser{
		File: file,
		cleanup: func() {
			_ = v.store.Delete(item.ID)
		},
	}, entry, nil
}

// cleanupReadSeekCloser 在关闭时回收服务端 filestore 临时文件。
type cleanupReadSeekCloser struct {
	*os.File
	cleanup func()
}

func (c *cleanupReadSeekCloser) Close() error {
	err := c.File.Close()
	if c.cleanup != nil {
		c.cleanup()
	}
	return err
}

// emptyReadSeekCloser 让空文件也能直接交给 http.ServeContent。
type emptyReadSeekCloser struct {
	*bytes.Reader
}

func (*emptyReadSeekCloser) Close() error { return nil }
