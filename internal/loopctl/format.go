package loopctl

import (
	"fmt"
	"strings"
)

// briefInputKeys 是工具入参里最优先展示的字段名（按常见关键字段顺序）。
// 优先匹配第一个找到的键，找不到就 JSON 截断兜底。
var briefInputKeys = []string{"command", "path", "subject", "to", "prompt", "name", "task_id", "items"}

// FormatToolCalls 把 LLM 返回的 tool_use blocks 渲染成可读字符串，给日志/调试用。
//
// 输出示例：
//
//	bash(command='ls -la') | task(prompt='research...')
//
// 每个工具只挑一个最有代表性的字段展示，字符串值统一按 maxValueLen 截断，
// 避免把巨型 content 字段（如 write_file 全文）灌进日志。
func FormatToolCalls(toolCalls []map[string]interface{}, maxValueLen int) string {
	if len(toolCalls) == 0 {
		return ""
	}
	parts := make([]string, 0, len(toolCalls))
	for _, tc := range toolCalls {
		name, _ := tc["name"].(string)
		if name == "" {
			name = "?"
		}
		inp, _ := tc["input"].(map[string]interface{})
		brief := ""
		for _, key := range briefInputKeys {
			v, ok := inp[key]
			if !ok {
				continue
			}
			if s, ok := v.(string); ok {
				brief = fmt.Sprintf("%s=%s", key, pyRepr(truncate(s, maxValueLen)))
			} else {
				brief = fmt.Sprintf("%s=%s", key, truncate(PyDumps(v), maxValueLen))
			}
			break
		}
		if brief == "" {
			brief = truncate(PyDumps(inp), maxValueLen)
		}
		parts = append(parts, fmt.Sprintf("%s(%s)", name, brief))
	}
	return strings.Join(parts, " | ")
}

// truncate 按 rune 截断并在超长时追加省略号（与 Python v[:n]+"…" 一致）。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// pyRepr 近似 Python 对字符串的 repr（单引号包裹）。仅用于日志展示，不参与指纹。
func pyRepr(s string) string {
	return "'" + s + "'"
}
