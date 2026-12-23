package ext

import "github.com/kinwyb/buibuiCodex/internal/common/messages"

// turnIDFromMeta 读取逻辑 TurnID（root）与本次实际执行的 RunTurnID。
//
// 使用 agent 无关的中性键 root_turn_id / turn_id，codex 与远程 agent 共用。
func turnIDFromMeta(meta *messages.MetaData) (rootTurnID, runTurnID string) {
	if meta == nil {
		return "", ""
	}
	return meta.GetString(messages.MetaDataRootTurnID), meta.GetString(messages.MetaDataTurnID)
}
