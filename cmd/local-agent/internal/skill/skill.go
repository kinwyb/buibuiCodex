// Package skill 存放随本机 app 分发的内置技能。
//
// 数字分身固定加载 digital-twin-response（只回复业务结果，不描述界面过程），
// 服务端只下发技能名，本机按名解析——所以技能文件必须在 codex 的技能列表里。
package skill

import (
	_ "embed"
	"os"
	"path/filepath"
)

// DigitalTwinResponseName 数字分身回复规范技能名（与服务端约定一致）。
const DigitalTwinResponseName = "digital-twin-response"

//go:embed digital-twin-response/SKILL.md
var digitalTwinResponse []byte

// Ensure 把内置技能写到 dir 下（覆盖旧版本），返回技能根目录。
// 根目录下每个子目录是一个技能（<dir>/<skill>/SKILL.md），可直接作为 codex 的 extraRoots。
func Ensure(dir string) (string, error) {
	target := filepath.Join(dir, DigitalTwinResponseName, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(target, digitalTwinResponse, 0o644); err != nil {
		return "", err
	}
	return dir, nil
}
