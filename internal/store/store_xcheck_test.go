package store

import (
	"os"
	"testing"
)

// TestCrossCompatPython 是与 Python 版共用同一 .gena.db 的交叉兼容验证。
// 默认 skip；交叉验证时由 Python 先用 TaskManager/MessageBus 写入，再设
// ATLAS_XCHECK_DB 指向该库运行：
//
//	ATLAS_XCHECK_DB=<db> go test ./internal/store -run TestCrossCompatPython -v
//
// 验证 Go 能读出 Python 写入的 task 与 inbox 消息（表结构 / blocked_by / extra
// 字节兼容，方案 §4.5），证明 Go 可直接接管 Python 的现有数据库。
func TestCrossCompatPython(t *testing.T) {
	dbPath := os.Getenv("ATLAS_XCHECK_DB")
	if dbPath == "" {
		t.Skip("未设 ATLAS_XCHECK_DB，跳过交叉兼容验证")
	}
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open Python 写的库失败: %v", err)
	}
	defer s.Close()

	tasks, err := s.ListDicts()
	if err != nil {
		t.Fatalf("读 Python 写的 task 失败: %v", err)
	}
	t.Logf("Go 读到 %d 个 Python 写的 task:", len(tasks))
	for _, tk := range tasks {
		owner := "null"
		if tk.Owner != nil {
			owner = *tk.Owner
		}
		t.Logf("  #%d %q status=%s owner=%s blockedBy=%v", tk.ID, tk.Subject, tk.Status, owner, tk.BlockedBy)
	}
	if len(tasks) == 0 {
		t.Error("应至少读到 1 个 Python 写的 task")
	}

	msgs, err := s.ReadInbox("lead")
	if err != nil {
		t.Fatalf("读 Python 写的 inbox 失败: %v", err)
	}
	t.Logf("Go 读到 lead 的 %d 条 Python 写的消息:", len(msgs))
	for _, m := range msgs {
		t.Logf("  %v", m)
	}
	if len(msgs) == 0 {
		t.Error("应至少读到 1 条 Python 写给 lead 的消息")
	}
}
