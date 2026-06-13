// tools 系统单测：路径逃逸防护、bash 黑名单、文件工具往返、Dispatcher 白名单。
package tools

import (
	"runtime"
	"strings"
	"testing"

	"atlas/internal/pathutil"
)

// === SafePath 路径逃逸防护 ===

func TestSafePathRejectsDotDotEscape(t *testing.T) {
	wd := t.TempDir()
	for _, bad := range []string{"../etc/passwd", "a/b/../../../x", "../../.."} {
		if _, err := pathutil.SafePath(wd, bad); err == nil {
			t.Errorf("期望拒绝 ../ 逃逸: %q", bad)
		}
	}
	// 正常相对路径应通过且落在 workDir 内
	got, err := pathutil.SafePath(wd, "sub/file.txt")
	if err != nil {
		t.Fatalf("正常路径不应报错: %v", err)
	}
	if !strings.HasPrefix(got, wd) {
		t.Errorf("解析结果应在 workDir 内: %s (wd=%s)", got, wd)
	}
}

func TestSafePathRejectsAbsoluteEscape(t *testing.T) {
	wd := t.TempDir()
	outside := "/etc/passwd"
	if runtime.GOOS == "windows" {
		outside = `C:\Windows\System32\drivers\etc\hosts`
	}
	if _, err := pathutil.SafePath(wd, outside); err == nil {
		t.Errorf("期望拒绝越界绝对路径: %s", outside)
	}
}

// === bash 黑名单 ===

func TestBashBlocksDangerous(t *testing.T) {
	bt := &bashTool{workDir: t.TempDir()}
	for _, danger := range []string{"rm -rf / ", "sudo rm x", "shutdown now", "reboot", "echo x > /dev/null"} {
		r := bt.Run(map[string]interface{}{"command": danger})
		if !r.Error {
			t.Errorf("危险命令应被拦截: %q", danger)
		}
		if s, _ := r.Content.(string); !strings.Contains(s, "危险命令被阻止") {
			t.Errorf("应返回阻止消息: %q → %v", danger, r.Content)
		}
	}
}

func TestBashRunsSimple(t *testing.T) {
	bt := &bashTool{workDir: t.TempDir()}
	r := bt.Run(map[string]interface{}{"command": "echo hello123"})
	if r.Error {
		t.Fatalf("echo 不应出错: %v", r.Content)
	}
	if !r.Changed || !r.Done {
		t.Errorf("echo 应 CHANGED+DONE: %+v", r)
	}
	if s, _ := r.Content.(string); !strings.Contains(s, "hello123") {
		t.Errorf("应包含 echo 输出: %v", r.Content)
	}
}

// === read/write/edit 往返 + ToolResult 状态 ===

func TestWriteReadEditRoundtrip(t *testing.T) {
	wd := t.TempDir()
	wt := &writeFileTool{workDir: wd}
	rt := &readFileTool{workDir: wd}
	et := &editFileTool{workDir: wd}

	// write → CHANGED（含子目录自动创建、中文）
	r := wt.Run(map[string]interface{}{"path": "a/b.txt", "content": "你好\n世界"})
	if !r.Changed || r.Error {
		t.Fatalf("write 应 CHANGED: %+v", r)
	}
	// write 相同内容 → NO_CHANGE
	r = wt.Run(map[string]interface{}{"path": "a/b.txt", "content": "你好\n世界"})
	if r.Changed {
		t.Errorf("write 相同内容应 NO_CHANGE: %+v", r)
	}
	// read 完整
	r = rt.Run(map[string]interface{}{"path": "a/b.txt"})
	if s, _ := r.Content.(string); s != "你好\n世界" {
		t.Errorf("read 内容不符: %q", s)
	}
	// read with limit=1 → 截断 + "还有 N 行"
	r = rt.Run(map[string]interface{}{"path": "a/b.txt", "limit": float64(1)})
	if s, _ := r.Content.(string); !strings.Contains(s, "你好") || !strings.Contains(s, "还有 1 行") {
		t.Errorf("read limit 不符: %q", s)
	}
	// edit → CHANGED
	r = et.Run(map[string]interface{}{"path": "a/b.txt", "old_text": "世界", "new_text": "Go"})
	if !r.Changed || r.Error {
		t.Fatalf("edit 应 CHANGED: %+v", r)
	}
	r = rt.Run(map[string]interface{}{"path": "a/b.txt"})
	if s, _ := r.Content.(string); s != "你好\nGo" {
		t.Errorf("edit 后内容不符: %q", s)
	}
	// edit 找不到文本 → error 且 done=true（对齐 Python）
	r = et.Run(map[string]interface{}{"path": "a/b.txt", "old_text": "NOTEXIST", "new_text": "x"})
	if !r.Error || !r.Done {
		t.Errorf("edit 找不到文本应 error+done: %+v", r)
	}
}

func TestReadRejectsEscape(t *testing.T) {
	rt := &readFileTool{workDir: t.TempDir()}
	r := rt.Run(map[string]interface{}{"path": "../../../etc/passwd"})
	if !r.Error {
		t.Error("read 越界路径应返回 error")
	}
}

// === Dispatcher 白名单 ===

func TestDispatcherNilRoleAllOpen(t *testing.T) {
	d := NewDispatcher(nil)
	RegisterBaseTools(d, t.TempDir())
	if d.Handler("bash") == nil {
		t.Error("nil role 应全开，bash 不应被禁")
	}
	if n := len(d.Schemas()); n != 5 {
		t.Errorf("应注册 5 个 base 工具，得到 %d", n)
	}
}

func TestDispatcherRoleWhitelist(t *testing.T) {
	// core_tools 留空 = Tier1 全开（bash 在 Tier1）
	d := NewDispatcher(&RoleProfile{})
	RegisterBaseTools(d, t.TempDir())
	if d.Handler("bash") == nil {
		t.Error("Tier1 全开模式下 bash 应允许")
	}

	// core_tools 显式只给 read_file → 其余 base 工具被禁
	d2 := NewDispatcher(&RoleProfile{CoreTools: []string{"read_file"}})
	RegisterBaseTools(d2, t.TempDir())
	if d2.Handler("read_file") == nil {
		t.Error("read_file 在 core_tools 应允许")
	}
	if d2.Handler("bash") != nil {
		t.Error("bash 不在 core_tools 应被禁")
	}
	if n := len(d2.Schemas()); n != 1 {
		t.Errorf("白名单过滤后应只剩 1 个(read_file)，得到 %d", n)
	}
}

// fakeBGRunner 满足 BackgroundSSHRunner，仅用于断言 background_ssh_exec 是否被注册。
type fakeBGRunner struct{}

func (fakeBGRunner) RunSSH(host, command string, timeout int, execFn func(string, string, int) (bool, string)) string {
	return "ok"
}

// TestBackgroundSSHExecRegistration 锁定 main.go 的接线 bug：只有把 BackgroundSSHRunner
// 传给 RegisterSSHTools，background_ssh_exec 才会注册；不传则该工具不存在（曾是死代码）。
func TestBackgroundSSHExecRegistration(t *testing.T) {
	// 不传 runner → background_ssh_exec 不应注册
	d1 := NewDispatcher(&RoleProfile{EnableSSH: true})
	RegisterSSHTools(d1, t.TempDir())
	if d1.Handler("background_ssh_exec") != nil {
		t.Error("未传 BackgroundSSHRunner 时不应注册 background_ssh_exec")
	}
	// 传 runner → background_ssh_exec 应注册且白名单(EnableSSH)放行
	d2 := NewDispatcher(&RoleProfile{EnableSSH: true})
	RegisterSSHTools(d2, t.TempDir(), fakeBGRunner{})
	if d2.Handler("background_ssh_exec") == nil {
		t.Error("传入 BackgroundSSHRunner 后 background_ssh_exec 应注册并放行")
	}
}
