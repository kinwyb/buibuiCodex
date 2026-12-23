package proc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveExecutableAbsoluteAndLookPath(t *testing.T) {
	if got, err := resolveExecutable("/bin/sh"); err != nil || got != "/bin/sh" {
		t.Fatalf("resolveExecutable(/bin/sh) = %q err=%v", got, err)
	}
	if got, err := resolveExecutable("sh"); err != nil || !isExecutableFile(got) {
		t.Fatalf("resolveExecutable(sh) = %q err=%v", got, err)
	}
	if _, err := resolveExecutable("/nonexistent/buibui-codex"); err == nil {
		t.Fatal("不存在的绝对路径应报错")
	}
}

func TestResolveExecutableExpandsHomeAndExtraDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(binDir, "my-codex-bin")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveExecutable("~/bin/my-codex-bin"); err != nil || got != bin {
		t.Fatalf("~ 路径展开 = %q err=%v", got, err)
	}

	// 模拟 GUI 启动：PATH 里没有该目录，但属于常见目录
	oldExtra := extraExecDirs
	t.Cleanup(func() { extraExecDirs = oldExtra })
	extraExecDirs = []string{binDir}
	if got, err := resolveExecutable("my-codex-bin"); err != nil || got != bin {
		t.Fatalf("常见目录查找 = %q err=%v", got, err)
	}

	notExec := filepath.Join(binDir, "not-exec")
	if err := os.WriteFile(notExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveExecutable(notExec); err == nil {
		t.Fatal("不可执行文件应报错")
	}
}

func TestAugmentPathAddsHomebrewAndDedups(t *testing.T) {
	got := augmentPath("/usr/bin:/bin:/opt/homebrew/bin", "/opt/homebrew/bin/codex")
	parts := strings.Split(got, ":")
	count := 0
	for _, part := range parts {
		if part == "/opt/homebrew/bin" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("PATH 去重失败: %q", got)
	}
	if !strings.Contains(got, "/usr/bin") || !strings.Contains(got, "/bin") {
		t.Fatalf("PATH 丢失原有目录: %q", got)
	}
}

func TestBuildEnvAugmentsPathForGUILaunch(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	mgr := &localProcessManager{cfg: LocalProcessConfig{Env: map[string]string{"OPENAI_API_KEY": "k"}}}
	env := mgr.buildEnv("/opt/homebrew/bin/codex")

	var pathValue string
	hasKey := false
	for _, kv := range env {
		switch {
		case strings.HasPrefix(kv, "PATH="):
			pathValue = strings.TrimPrefix(kv, "PATH=")
		case kv == "OPENAI_API_KEY=k":
			hasKey = true
		}
	}
	if !strings.Contains(pathValue, "/opt/homebrew/bin") || !strings.Contains(pathValue, "/usr/bin") {
		t.Fatalf("PATH 未补齐: %q", pathValue)
	}
	if !hasKey {
		t.Fatal("配置注入的环境变量丢失")
	}
}
