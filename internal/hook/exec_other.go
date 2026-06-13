//go:build !windows

package hook

import "os/exec"

// shellCommand 在非 Windows 上用 sh -c 跑钩子命令（对标 Python shell=True）。
func shellCommand(command string) *exec.Cmd {
	return exec.Command("sh", "-c", command)
}
