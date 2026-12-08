package serv

import (
	"encoding/json/v2"
	"strings"
	"testing"
)

func Test_bigDataHandler(t *testing.T) {
	oldDir, oldURL := TmpDir, TmpUrl
	TmpDir = t.TempDir()
	TmpUrl = "http://example.test/tmp_file"
	t.Cleanup(func() {
		TmpDir = oldDir
		TmpUrl = oldURL
	})

	rows := make([]map[string]string, 100)
	for i := range rows {
		rows[i] = map[string]string{
			"订单号": "AT-001",
			"客户":  "AT",
			"数量":  "102",
		}
	}
	data := dataJson{
		Columns: []string{"订单号", "客户", "数量"},
		Data:    rows,
	}
	dataVal, _ := json.Marshal(data)
	result := bigDataHandler(string(dataVal))
	if !strings.Contains(result, "### 完整数据位置") || !strings.Contains(result, "行数: 100") {
		t.Fatalf("表格结果未按预期落盘: %s", result)
	}
}

func TestBigDataHandlerLeavesSchemaDataUntouched(t *testing.T) {
	oldDir, oldURL := TmpDir, TmpUrl
	TmpDir = t.TempDir()
	TmpUrl = "http://example.test/tmp_file"
	t.Cleanup(func() {
		TmpDir = oldDir
		TmpUrl = oldURL
	})

	padding := strings.Repeat("x", 6000)
	cases := map[string]string{
		"位置数组": `{"format":"schema-data/v2","layout":{},"schema":["array","",[]],"data":[["v1"],["v2"],["v3"]],"padding":"` + padding + `"}`,
		"命名对象": `{"data":{"text":"` + padding + `"}}`,
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			if got := bigDataHandler(payload); got != payload {
				t.Fatalf("bigDataHandler 改写了非表格结果: %s", got[:80])
			}
		})
	}
}
