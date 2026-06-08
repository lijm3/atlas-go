package tools

import (
	"path/filepath"
	"strings"
	"testing"

	"atlas/internal/store"
)

// TestTaskToolsRoundtrip 验证 task 工具注册 + 调用 + ToolResult 状态前缀。
func TestTaskToolsRoundtrip(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := NewDispatcher(nil) // role=nil 全开
	RegisterTaskTools(d, st)

	// create：Changed+Done → [DONE | CHANGED]
	h := d.Handler("task_create")
	if h == nil {
		t.Fatal("task_create 未注册")
	}
	out, _ := h.Run(map[string]interface{}{"subject": "test", "description": "d"}).ToLLMFormat().(string)
	if !strings.Contains(out, "[DONE | CHANGED]") || !strings.Contains(out, `"id": 1`) {
		t.Errorf("create 输出异常: %s", out)
	}

	// get：只读 → NO_CHANGE
	gout, _ := d.Handler("task_get").Run(map[string]interface{}{"task_id": float64(1)}).ToLLMFormat().(string)
	if !strings.Contains(gout, "NO_CHANGE") || !strings.Contains(gout, `"subject": "test"`) {
		t.Errorf("get 输出异常: %s", gout)
	}

	// list：渲染版含 "#1: test"
	lout, _ := d.Handler("task_list").Run(map[string]interface{}{}).ToLLMFormat().(string)
	if !strings.Contains(lout, "#1: test") {
		t.Errorf("list 应含任务1: %s", lout)
	}

	// update：加依赖（自依赖仅作格式验证）→ Changed
	uout, _ := d.Handler("task_update").Run(map[string]interface{}{
		"task_id": float64(1), "status": "in_progress",
	}).ToLLMFormat().(string)
	if !strings.Contains(uout, `"status": "in_progress"`) {
		t.Errorf("update 应改状态: %s", uout)
	}

	// claim：owner 固定 lead
	cout, _ := d.Handler("claim_task").Run(map[string]interface{}{"task_id": float64(1)}).ToLLMFormat().(string)
	if !strings.Contains(cout, "Claimed task #1 for lead") {
		t.Errorf("claim 输出异常: %s", cout)
	}

	// claim 不存在的任务 → Error
	eout, _ := d.Handler("claim_task").Run(map[string]interface{}{"task_id": float64(999)}).ToLLMFormat().(string)
	if !strings.Contains(eout, "ERROR") {
		t.Errorf("claim 不存在任务应标 ERROR: %s", eout)
	}
}
