package managers

import (
	"strings"
	"testing"
	"time"
)

func TestBackgroundRunDrain(t *testing.T) {
	b := NewBackgroundManager(".")
	msg := b.Run("echo hello", 10)
	if !strings.Contains(msg, "started") {
		t.Errorf("Run 应返回 started 提示，得到 %q", msg)
	}

	// 轮询等待后台命令完成并投递通知
	var notifs []map[string]interface{}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if notifs = b.Drain(); len(notifs) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(notifs) == 0 {
		t.Fatal("应收到后台完成通知")
	}
	if notifs[0]["status"] != "completed" {
		t.Errorf("状态应为 completed，得到 %v", notifs[0]["status"])
	}
	if !strings.Contains(notifs[0]["result"].(string), "hello") {
		t.Errorf("结果应含 hello，得到 %v", notifs[0]["result"])
	}
	// 通知已被取走，再 Drain 应为空
	if again := b.Drain(); len(again) != 0 {
		t.Errorf("通知应已取走，得到 %d 条", len(again))
	}
}

func TestBackgroundCheck(t *testing.T) {
	b := NewBackgroundManager(".")
	if got := b.Check(""); got != "No bg tasks." {
		t.Errorf("空管理器 Check 应返回 No bg tasks.，得到 %q", got)
	}
	if got := b.Check("nonexist"); !strings.Contains(got, "Unknown") {
		t.Errorf("未知 tid 应返回 Unknown，得到 %q", got)
	}
}
