package messages

// LocaleLanguages 支持的回复语言：locale => 语言名。
// 入口按此表校验取值，注入指令也从此表取语言名，保持单一数据源。
var LocaleLanguages = map[string]string{
	"zh-CN": "简体中文",
	"en-US": "English",
	"vi-VN": "Tiếng Việt",
}
