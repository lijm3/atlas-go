package tools

import (
	"strings"

	"atlas/internal/loopctl"
	"atlas/internal/store"
)

// RegisterTaskTools 注册 task 持久任务工具集（对标 Python ToolDispatcher 的
// task_create/task_get/task_update/task_list + claim_task），共享一个 *store.Store。
//
// 与 Python 的差异：Python 的 task handler 返回裸 string，这里统一包成 ToolResult
// 带 [DONE|CHANGED|NO_CHANGE] 状态前缀，符合 atlas「所有工具应返回 ToolResult」约定
// （CLAUDE.md），让无进展检测与模型自抑制更准。
func RegisterTaskTools(d *Dispatcher, st *store.Store) {
	d.Register(&funcTool{
		name: "task_create",
		schema: schema("task_create", "Create a persistent file task.",
			map[string]interface{}{"subject": strProp(), "description": strProp()}, "subject"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			subject, _ := in["subject"].(string)
			description, _ := in["description"].(string)
			out, err := st.Create(subject, description)
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
		},
	})

	d.Register(&funcTool{
		name: "task_get",
		schema: schema("task_get", "Get task details by ID.",
			map[string]interface{}{"task_id": intProp()}, "task_id"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			tid, ok := toInt64(in["task_id"])
			if !ok {
				return errResult("错误: task_id 缺失或非整数")
			}
			out, err := st.Get(tid)
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: false, Done: true}
		},
	})

	d.Register(&funcTool{
		name: "task_update",
		schema: schema("task_update", "Update task status or dependencies.",
			map[string]interface{}{
				"task_id": intProp(),
				"status": map[string]interface{}{"type": "string",
					"enum": []string{"pending", "in_progress", "completed", "deleted"}},
				"add_blocked_by":    map[string]interface{}{"type": "array", "items": intProp()},
				"remove_blocked_by": map[string]interface{}{"type": "array", "items": intProp()},
			}, "task_id"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			tid, ok := toInt64(in["task_id"])
			if !ok {
				return errResult("错误: task_id 缺失或非整数")
			}
			status, _ := in["status"].(string)
			out, err := st.Update(tid, status, toInt64Slice(in["add_blocked_by"]), toInt64Slice(in["remove_blocked_by"]))
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
		},
	})

	d.Register(&funcTool{
		name:   "task_list",
		schema: schema("task_list", "List all tasks.", map[string]interface{}{}),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			out, err := st.ListAll()
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: false, Done: true}
		},
	})

	d.Register(&funcTool{
		name: "claim_task",
		schema: schema("claim_task", "Claim a task from the board.",
			map[string]interface{}{"task_id": intProp()}, "task_id"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			tid, ok := toInt64(in["task_id"])
			if !ok {
				return errResult("错误: task_id 缺失或非整数")
			}
			out, err := st.Claim(tid, "lead") // owner 固定 "lead"（对齐 Python claim_task handler）
			if err != nil {
				return errResult("错误: %v", err)
			}
			changed := !strings.HasPrefix(out, "Error:")
			return &loopctl.ToolResult{Content: out, Changed: changed, Done: true, Error: !changed}
		},
	})
}

// toInt64 把 JSON 数字（反序列化后是 float64）转 int64。
func toInt64(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

// toInt64Slice 把 JSON 数组（[]interface{} of float64）转 []int64；非数组返回 nil。
func toInt64Slice(v interface{}) []int64 {
	arr, ok := v.([]interface{})
	if !ok {
		return nil
	}
	out := make([]int64, 0, len(arr))
	for _, x := range arr {
		if n, ok := toInt64(x); ok {
			out = append(out, n)
		}
	}
	return out
}
