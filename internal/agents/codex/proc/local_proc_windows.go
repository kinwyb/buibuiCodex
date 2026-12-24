//go:build windows

package proc

import "os/exec"

// configureProcessGroup Windows 不设置 Unix 进程组属性。
func configureProcessGroup(*exec.Cmd) {}

// terminateProcess Windows 没有 SIGTERM，直接结束子进程。
func terminateProcess(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}

// killProcess 超时后再次确保子进程已结束。
func killProcess(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
