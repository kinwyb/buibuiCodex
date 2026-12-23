package common

import (
	"crypto/sha256"
	"encoding/hex"
)

const maxViewerIDLen = 64

// ViewerID 生成满足服务端约束（[A-Za-z0-9-]，长度 ≤ 64）的 twin 执行器标识。
// 超长 userID 取 sha256 前 16 个十六进制字符，保证结果稳定且合法。
func ViewerID(userID string) string {
	candidate := "twin-" + userID
	if len(candidate) <= maxViewerIDLen {
		return candidate
	}
	sum := sha256.Sum256([]byte(userID))
	return "twin-" + hex.EncodeToString(sum[:])[:16]
}
