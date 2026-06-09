package loopctl

import "strings"

// ToolResult 标准化工具返回结构（对标 Python ToolResult dataclass）。
// 通过 Done/Changed/Error 标志给模型可读的“状态信号”，降低无效重复调用。
type ToolResult struct {
	// Content 既可是纯文本字符串（绝大多数工具），也可是 Anthropic content
	// block 列表 []map[string]interface{}（read_image 等透传 image block 时用）。
	Content  interface{}
	Changed  bool
	Done     bool
	Error    bool
	Metadata map[string]interface{}
}

// NewToolResult 构造默认结果：Changed=true（与 Python dataclass 默认一致）。
func NewToolResult(content interface{}) *ToolResult {
	return &ToolResult{Content: content, Changed: true, Metadata: map[string]interface{}{}}
}

// statusLine 生成 "[DONE | CHANGED]" 形式的状态前缀。
// 标志顺序与 Python 一致：DONE、CHANGED、ERROR，最后是 NO_CHANGE
// （仅当既未变更也无错误时追加）。
func (r *ToolResult) statusLine() string {
	var flags []string
	if r.Done {
		flags = append(flags, "DONE")
	}
	if r.Changed {
		flags = append(flags, "CHANGED")
	}
	if r.Error {
		flags = append(flags, "ERROR")
	}
	if !r.Changed && !r.Error {
		flags = append(flags, "NO_CHANGE")
	}
	if len(flags) == 0 {
		return ""
	}
	return "[" + strings.Join(flags, " | ") + "]"
}

// ToLLMFormat 生成模型可读输出：
//   - Content 为 string：返回 "[DONE | CHANGED]\n<content>" 文本；
//   - Content 为 []map[string]interface{}：返回 [status_text_block, *content]，
//     可直接作为 tool_result.content 透传给 Anthropic Messages 协议。
func (r *ToolResult) ToLLMFormat() interface{} {
	status := r.statusLine()
	if blocks, ok := r.Content.([]map[string]interface{}); ok {
		out := make([]map[string]interface{}, 0, len(blocks)+1)
		if status != "" {
			out = append(out, map[string]interface{}{"type": "text", "text": status})
		}
		out = append(out, blocks...)
		return out
	}
	// 文本分支
	contentStr, _ := r.Content.(string)
	if status != "" {
		return status + "\n" + contentStr
	}
	return contentStr
}
