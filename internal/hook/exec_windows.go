//go:build windows

package hook

import (
	"os/exec"
	"syscall"
)

// shellCommand 在 Windows 上用 cmd /c 跑钩子命令。
//
// 关键：用 SysProcAttr.CmdLine 传原始命令行，绕开 Go 默认的 arg 转义。否则
// exec.Command("cmd","/c", command) 会把 command 里包裹路径的 " 转义成 \"，
// cmd.exe 解析失败（报"不是内部或外部命令"）。原始 passthrough 与 Python
// subprocess.run(command, shell=True) 行为一致——带空格 / 引号的钩子命令也能跑。
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd /c " + command}
	return cmd
}
