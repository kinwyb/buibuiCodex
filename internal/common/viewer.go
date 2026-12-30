package common

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	maxViewerIDLen     = 64
	twinViewerIDPrefix = "twin-"
)

// ViewerID 生成满足服务端约束（[A-Za-z0-9-]，长度 ≤ 64）的 twin 执行器标识。
// 超长 userID 取 sha256 前 16 个十六进制字符，保证结果稳定且合法。
func ViewerID(userID string) string {
	candidate := twinViewerIDPrefix + userID
	if len(candidate) <= maxViewerIDLen {
		return candidate
	}
	sum := sha256.Sum256([]byte(userID))
	return twinViewerIDPrefix + hex.EncodeToString(sum[:])[:16]
}

// IsTwinViewerID 判断 viewerID 是否来自数字分身页面（twin-runner / local-agent）。
// 这类连接不算用户的主连接，避免无头页面先连上后把人工页面挤成临时会话。
func IsTwinViewerID(viewerID string) bool {
	return strings.HasPrefix(viewerID, twinViewerIDPrefix)
}
