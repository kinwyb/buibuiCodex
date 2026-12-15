package twinrunner

import (
	"crypto/sha256"
	"encoding/hex"
)

const maxViewerIDLen = 64

// ViewerID 生成满足服务端约束的 twin 执行器标识。
func ViewerID(userID string) string {
	candidate := "twin-" + userID
	if len(candidate) <= maxViewerIDLen {
		return candidate
	}
	sum := sha256.Sum256([]byte(userID))
	return "twin-" + hex.EncodeToString(sum[:])[:16]
}
