package files

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type TempFile struct {
	root string
}

func NewTempFile(root string) *TempFile {
	return &TempFile{root: root}
}

// Write 写文件
func (t *TempFile) Write(dirPath string, filename string, data []byte) (string, string) {
	ext := strings.ToLower(filepath.Ext(filename))

	tmpFile := filepath.Join(t.root, time.Now().Format("20060102"), dirPath)

	if _, err := os.Stat(tmpFile); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			me := os.MkdirAll(tmpFile, os.ModePerm)
			if me != nil {
				return fmt.Sprintf("临时文件目录创建失败: %s", me.Error()), ext
			}
		}
	}
	tmp := filepath.Join(tmpFile, filename)
	err := os.WriteFile(tmp, data, os.ModePerm)
	if err != nil {
		return fmt.Sprintf("文件保存失败：%s", err.Error()), ext
	}
	return tmp, ext
}
