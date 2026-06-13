// Package managers 是并发管理器（对标 Python managers/）：后台任务 / 队友 / 钩子。
// Go 用 goroutine + channel + context 替代 Python 的 threading.Thread(daemon=True) + 轮询。
package managers

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// bgTask 是一个后台任务的状态。
type bgTask struct {
	status  string // running / completed / error
	command string
	result  string
}

// BackgroundManager 异步执行命令（对标 Python managers/background_manager.py）。
// Python 用 threading.Thread + queue.Queue；这里用 goroutine + buffered channel。
// 实现 agent.BackgroundDrainer（Drain）与 tools.BackgroundRunner（Run/Check）两个接口。
type BackgroundManager struct {
	mu      sync.Mutex
	tasks   map[string]*bgTask
	order   []string // 保持任务创建顺序，使 Check 列表稳定
	notifs  chan map[string]interface{}
	workDir string
	counter int
}

// NewBackgroundManager 构造后台管理器。
func NewBackgroundManager(workDir string) *BackgroundManager {
	return &BackgroundManager{
		tasks:   map[string]*bgTask{},
		notifs:  make(chan map[string]interface{}, 256),
		workDir: workDir,
	}
}

// Run 在后台 goroutine 执行命令，立即返回任务 ID 提示（对标 Python run）。
func (b *BackgroundManager) Run(command string, timeout int) string {
	if timeout <= 0 {
		timeout = 120
	}
	b.mu.Lock()
	b.counter++
	tid := fmt.Sprintf("bg%d", b.counter)
	b.tasks[tid] = &bgTask{status: "running", command: command}
	b.order = append(b.order, tid)
	b.mu.Unlock()

	go b.exec(tid, command, timeout)
	return fmt.Sprintf("Background task %s started: %s", tid, truncateRunes(command, 80))
}

func (b *BackgroundManager) exec(tid, command string, timeout int) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.Dir = b.workDir
	out, err := cmd.CombinedOutput()

	status, result := "completed", strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		status, result = "error", "(timeout)"
	} else if err != nil {
		if _, isExit := err.(*exec.ExitError); !isExit {
			status, result = "error", err.Error() // 启动失败（命令找不到等）
		}
	}
	if result == "" {
		result = "(no output)"
	}
	result = truncateRunes(result, 50000)

	b.mu.Lock()
	b.tasks[tid].status = status
	b.tasks[tid].result = result
	b.mu.Unlock()

	// 通知（截断到 500 字符，对齐 Python）；channel 满则丢弃，绝不阻塞执行 goroutine
	select {
	case b.notifs <- map[string]interface{}{"task_id": tid, "status": status, "result": truncateRunes(result, 500)}:
	default:
	}
}

// RunSSH 在后台执行远程 SSH 命令。execFn 由 tools/ssh.go 注入，复用既有 SSH pool、凭据与安全检查。
func (b *BackgroundManager) RunSSH(host, command string, timeout int, execFn func(string, string, int) (bool, string)) string {
	if timeout <= 0 {
		timeout = 600
	}
	b.mu.Lock()
	b.counter++
	tid := fmt.Sprintf("ssh-%d", b.counter)
	b.tasks[tid] = &bgTask{status: "running", command: fmt.Sprintf("[%s] %s", host, command)}
	b.order = append(b.order, tid)
	b.mu.Unlock()

	go b.execSSH(tid, host, command, timeout, execFn)
	return fmt.Sprintf("Background SSH task %s started on %s: %s", tid, host, truncateRunes(command, 60))
}

func (b *BackgroundManager) execSSH(tid, host, command string, timeout int, execFn func(string, string, int) (bool, string)) {
	status, result := "error", ""
	if execFn == nil {
		result = "missing ssh executor"
	} else {
		ok, out := execFn(host, command, timeout)
		if ok {
			status = "completed"
		}
		result = out
	}
	if result == "" {
		result = "(no output)"
	}
	result = truncateRunes(result, 50000)

	b.mu.Lock()
	b.tasks[tid].status = status
	b.tasks[tid].result = result
	b.mu.Unlock()

	select {
	case b.notifs <- map[string]interface{}{"task_id": tid, "status": status, "result": truncateRunes(result, 500)}:
	default:
	}
}

// Check 查询任务状态（tid 为空时列出全部，对标 Python check）。
func (b *BackgroundManager) Check(tid string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if tid != "" {
		t, ok := b.tasks[tid]
		if !ok {
			return "Unknown: " + tid
		}
		r := t.result
		if r == "" {
			r = "(running)"
		}
		return fmt.Sprintf("[%s] %s", t.status, r)
	}
	if len(b.order) == 0 {
		return "No bg tasks."
	}
	ids := append([]string{}, b.order...)
	sort.Strings(ids)
	lines := make([]string, 0, len(ids))
	for _, k := range ids {
		v := b.tasks[k]
		lines = append(lines, fmt.Sprintf("%s: [%s] %s", k, v.status, truncateRunes(v.command, 60)))
	}
	return strings.Join(lines, "\n")
}

// Drain 排空通知队列（对标 Python drain）。实现 agent.BackgroundDrainer。
func (b *BackgroundManager) Drain() []map[string]interface{} {
	var out []map[string]interface{}
	for {
		select {
		case n := <-b.notifs:
			out = append(out, n)
		default:
			return out
		}
	}
}

// truncateRunes 按 rune 截断到 n（中文安全）。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
