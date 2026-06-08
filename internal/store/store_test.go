package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// 找到指定 id 的任务（测试辅助）。
func findTask(t *testing.T, s *Store, id int64) Task {
	t.Helper()
	dtos, err := s.ListDicts()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dtos {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("未找到任务 #%d", id)
	return Task{}
}

func TestTaskCreateGet(t *testing.T) {
	s := newTestStore(t)
	out, err := s.Create("写文档", "细节")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id": 1`, `"subject": "写文档"`, `"description": "细节"`,
		`"status": "pending"`, `"owner": null`, `"blockedBy": []`} {
		if !strings.Contains(out, want) {
			t.Errorf("Create 输出缺 %q:\n%s", want, out)
		}
	}
	got, err := s.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if got != out {
		t.Errorf("Get 与 Create 输出应一致:\nGet=%s\nCreate=%s", got, out)
	}
}

func TestTaskGetNotFound(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Get(999); err == nil {
		t.Error("不存在的任务 Get 应返回 error")
	}
}

func TestTaskBlockedByAddRemove(t *testing.T) {
	s := newTestStore(t)
	s.Create("a", "")
	s.Create("b", "")
	s.Create("c", "") // id=3
	// add [2,1] → 去重排序为 [1,2]
	if _, err := s.Update(3, "", []int64{2, 1}, nil); err != nil {
		t.Fatal(err)
	}
	t3 := findTask(t, s, 3)
	if len(t3.BlockedBy) != 2 || t3.BlockedBy[0] != 1 || t3.BlockedBy[1] != 2 {
		t.Errorf("add 后应为 [1 2]（排序去重），得到 %v", t3.BlockedBy)
	}
	// remove 1 → 剩 [2]
	if _, err := s.Update(3, "", nil, []int64{1}); err != nil {
		t.Fatal(err)
	}
	t3 = findTask(t, s, 3)
	if len(t3.BlockedBy) != 1 || t3.BlockedBy[0] != 2 {
		t.Errorf("remove 后应剩 [2]，得到 %v", t3.BlockedBy)
	}
}

func TestTaskCompletedUnblocks(t *testing.T) {
	s := newTestStore(t)
	s.Create("dep", "")  // id=1
	s.Create("main", "") // id=2
	s.Update(2, "", []int64{1}, nil)
	s.Update(1, "completed", nil, nil) // 完成 1 → 解锁 2
	if t2 := findTask(t, s, 2); len(t2.BlockedBy) != 0 {
		t.Errorf("完成 1 后任务2 应被解锁，blockedBy=%v", t2.BlockedBy)
	}
}

func TestTaskCompletedUnblockPrecise(t *testing.T) {
	// 粗筛 LIKE 误命中防护：完成 2 不应影响仅依赖 [12] 的任务
	s := newTestStore(t)
	for i := 0; i < 12; i++ {
		s.Create("t", "") // id 1..12
	}
	s.Update(1, "", []int64{12}, nil) // 任务1 依赖 [12]
	s.Update(2, "completed", nil, nil)
	if t1 := findTask(t, s, 1); len(t1.BlockedBy) != 1 || t1.BlockedBy[0] != 12 {
		t.Errorf("完成 2 不应影响依赖 [12] 的任务1，得到 %v", t1.BlockedBy)
	}
}

func TestTaskDeleted(t *testing.T) {
	s := newTestStore(t)
	s.Create("x", "")
	msg, err := s.Update(1, "deleted", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "deleted") {
		t.Errorf("期望删除提示，得到 %q", msg)
	}
	if _, err := s.Get(1); err == nil {
		t.Error("删除后 Get 应失败")
	}
}

func TestTryClaimAtomic(t *testing.T) {
	s := newTestStore(t)
	s.Create("task", "")
	ok1, _ := s.TryClaim(1, "alice")
	ok2, _ := s.TryClaim(1, "bob")
	if !ok1 {
		t.Error("首次认领应成功")
	}
	if ok2 {
		t.Error("二次认领应失败（已被 alice 抢走）")
	}
}

func TestFindClaimable(t *testing.T) {
	s := newTestStore(t)
	s.Create("free", "")             // id=1：可认领
	s.Create("blocked", "")          // id=2
	s.Update(2, "", []int64{1}, nil) // 2 有依赖 → 不可
	s.Create("owned", "")            // id=3
	s.Claim(3, "x")                  // 3 有 owner → 不可
	cs, err := s.FindClaimable()
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].ID != 1 {
		t.Errorf("仅任务1 可认领，得到 %v", cs)
	}
}

func TestBusSendReadInbox(t *testing.T) {
	s := newTestStore(t)
	s.Send("alice", "bob", "hello", "message", nil)
	s.Send("alice", "bob", "world", "message", map[string]interface{}{"priority": "high"})
	msgs, err := s.ReadInbox("bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("期望 2 条，得到 %d", len(msgs))
	}
	if msgs[0]["type"] != "message" || msgs[0]["from"] != "alice" || msgs[0]["content"] != "hello" {
		t.Errorf("第一条字段错误: %v", msgs[0])
	}
	if msgs[1]["priority"] != "high" {
		t.Errorf("extra 应铺平 priority=high，得到 %v", msgs[1])
	}
	if again, _ := s.ReadInbox("bob"); len(again) != 0 {
		t.Errorf("读后应清空，得到 %d 条", len(again))
	}
}

func TestBusBroadcast(t *testing.T) {
	s := newTestStore(t)
	msg, _ := s.Broadcast("alice", "notice", []string{"alice", "bob", "carol"})
	if !strings.Contains(msg, "2") {
		t.Errorf("应广播给 2 人（排除自己），得到 %q", msg)
	}
	b, _ := s.ReadInbox("bob")
	c, _ := s.ReadInbox("carol")
	a, _ := s.ReadInbox("alice")
	if len(b) != 1 || len(c) != 1 {
		t.Error("bob/carol 各应收到 1 条")
	}
	if len(a) != 0 {
		t.Error("alice 不应收到自己的广播")
	}
	if len(b) == 1 && b[0]["type"] != "broadcast" {
		t.Errorf("广播类型应为 broadcast，得到 %v", b[0]["type"])
	}
}
