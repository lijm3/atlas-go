package tools

import (
	"strings"
	"testing"
)

func TestCheckRemoteCommand(t *testing.T) {
	for _, c := range []string{"rm -rf / ", "sudo ls", "shutdown", "reboot now", "x > /dev/null"} {
		if checkRemoteCommand(c) == "" {
			t.Errorf("应拦截远程危险命令: %q", c)
		}
	}
	if checkRemoteCommand("ls -la") != "" {
		t.Error("正常命令不应拦截")
	}
}

func TestRemoteSafePath(t *testing.T) {
	host := &hostConfig{Name: "h", AllowedPrefix: "/data/app/"}
	// 相对路径 → 拼到 allowed_prefix 下
	if got, err := remoteSafePath(host, "logs/x.log"); err != nil || got != "/data/app/logs/x.log" {
		t.Errorf("相对路径解析错: got=%q err=%v", got, err)
	}
	// prefix 内的绝对路径
	if got, err := remoteSafePath(host, "/data/app/a"); err != nil || got != "/data/app/a" {
		t.Errorf("prefix 内绝对路径错: got=%q err=%v", got, err)
	}
	// .. 逃逸
	if _, err := remoteSafePath(host, "../../../etc/passwd"); err == nil {
		t.Error("应拒绝 .. 逃逸出白名单")
	}
	// 越界绝对路径
	if _, err := remoteSafePath(host, "/etc/passwd"); err == nil {
		t.Error("应拒绝越界绝对路径")
	}
}

func TestSSHHostRegistry(t *testing.T) {
	pool := newSSHPool(t.TempDir())
	msg, err := pool.registerRuntimeHost("h1", "1.2.3.4", "root", "pw", "/data", 22, "")
	if err != nil || !strings.Contains(msg, "h1") {
		t.Fatalf("注册失败: err=%v msg=%q", err, msg)
	}
	h, err := pool.getHost("h1")
	if err != nil || h.Hostname != "1.2.3.4" || h.AllowedPrefix != "/data/" {
		t.Errorf("getHost 错: %+v err=%v", h, err)
	}
	if lst := pool.listHosts(); !strings.Contains(lst, "h1") || !strings.Contains(lst, "[runtime]") {
		t.Errorf("listHosts 应含 h1 [runtime]: %s", lst)
	}
	pool.unregisterRuntimeHost("h1")
	if _, err := pool.getHost("h1"); err == nil {
		t.Error("注销后 getHost 应失败")
	}
}

func TestSSHRegisterValidation(t *testing.T) {
	pool := newSSHPool(t.TempDir())
	if _, err := pool.registerRuntimeHost("", "h", "u", "p", "/d", 22, ""); err == nil {
		t.Error("空 name 应拒绝")
	}
	if _, err := pool.registerRuntimeHost("n", "h", "u", "", "/d", 22, ""); err == nil {
		t.Error("空 password 应拒绝")
	}
}
