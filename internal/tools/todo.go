package tools

import (
	"fmt"
	"strings"
	"sync"

	"atlas/internal/loopctl"
)

// TodoManager 是会话内任务清单（对标 Python managers/todo_manager.py）：
// 最多 20 项、最多 1 个 in_progress、三态 pending/in_progress/completed。
type TodoManager struct {
	mu    sync.Mutex
	items []todoItem
}

type todoItem struct {
	Content    string
	Status     string
	ActiveForm string
}

// NewTodoManager 构造空清单。
func NewTodoManager() *TodoManager { return &TodoManager{} }

// Update 替换整个 todo 列表（校验后），返回渲染文本；校验失败返回 error。
func (tm *TodoManager) Update(items []map[string]interface{}) (string, error) {
	validated := make([]todoItem, 0, len(items))
	inProgress := 0
	for i, raw := range items {
		content := strings.TrimSpace(asString(raw["content"]))
		status := strings.ToLower(strings.TrimSpace(asString(raw["status"])))
		if status == "" {
			status = "pending"
		}
		af := strings.TrimSpace(asString(raw["activeForm"]))
		if content == "" {
			return "", fmt.Errorf("项 %d: content 必需", i)
		}
		if status != "pending" && status != "in_progress" && status != "completed" {
			return "", fmt.Errorf("项 %d: 无效状态 %q", i, status)
		}
		if af == "" {
			return "", fmt.Errorf("项 %d: activeForm 必需", i)
		}
		if status == "in_progress" {
			inProgress++
		}
		validated = append(validated, todoItem{content, status, af})
	}
	if len(validated) > 20 {
		return "", fmt.Errorf("最多 20 个 todos")
	}
	if inProgress > 1 {
		return "", fmt.Errorf("只允许一个 in_progress")
	}
	tm.mu.Lock()
	tm.items = validated
	tm.mu.Unlock()
	return tm.Render(), nil
}

// Render 渲染为可读文本（对标 Python render）。
func (tm *TodoManager) Render() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if len(tm.items) == 0 {
		return "无 todos。"
	}
	symbols := map[string]string{"completed": "[x]", "in_progress": "[>]", "pending": "[ ]"}
	lines := make([]string, 0, len(tm.items)+1)
	done := 0
	for _, it := range tm.items {
		sym, ok := symbols[it.Status]
		if !ok {
			sym = "[?]"
		}
		suffix := ""
		if it.Status == "in_progress" {
			suffix = " <- " + it.ActiveForm
		}
		lines = append(lines, fmt.Sprintf("%s %s%s", sym, it.Content, suffix))
		if it.Status == "completed" {
			done++
		}
	}
	lines = append(lines, fmt.Sprintf("\n(%d/%d 已完成)", done, len(tm.items)))
	return strings.Join(lines, "\n")
}

// HasOpenItems 是否有未完成项。
func (tm *TodoManager) HasOpenItems() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	for _, it := range tm.items {
		if it.Status != "completed" {
			return true
		}
	}
	return false
}

// RegisterTodoTool 注册 TodoWrite 工具（入参 items，对齐 Python handler 的 kw["items"]）。
func RegisterTodoTool(d *Dispatcher, tm *TodoManager) {
	d.Register(&funcTool{
		name: "TodoWrite",
		schema: schema("TodoWrite", "Update task tracking list.",
			map[string]interface{}{"items": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"content":    strProp(),
						"status":     map[string]interface{}{"type": "string", "enum": []string{"pending", "in_progress", "completed"}},
						"activeForm": strProp(),
					},
					"required": []string{"content", "status", "activeForm"},
				},
			}}, "items"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			rawItems, _ := in["items"].([]interface{})
			items := make([]map[string]interface{}, 0, len(rawItems))
			for _, r := range rawItems {
				if mm, ok := r.(map[string]interface{}); ok {
					items = append(items, mm)
				}
			}
			out, err := tm.Update(items)
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
		},
	})
}

// asString 安全转字符串（非字符串返回空）。
func asString(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
