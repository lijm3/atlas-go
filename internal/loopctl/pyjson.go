// Package loopctl 是 Agent 循环控制工具集（对标 Python utils/loop_control.py）：
//
//  1. 工具结果状态化（ToolResult）
//  2. 重复调用检测（LoopDetector）
//  3. 无进展检测（ProgressTracker）
//  4. 预算控制（BudgetController）
//  5. 工具调用的简短渲染（FormatToolCalls）
//
// 本文件实现 PyDumps —— 复刻 Python
//
//	json.dumps(obj, sort_keys=True, ensure_ascii=False)
//
// 的【字节级】输出，使 LoopDetector 指纹与 Python 版完全一致（方案 §5.3）。
package loopctl

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// PyDumps 把 v 序列化为与 Python json.dumps(v, sort_keys=True, ensure_ascii=False)
// 字节级一致的字符串。
//
// 关键差异（相对 Go 标准库 encoding/json）：
//   - 分隔符带空格：元素间 ", "，键值间 ": "（Python 默认）；
//   - 不转义 <、>、&（encoding/json 默认会转义它们）；
//   - 非 ASCII 原样输出（ensure_ascii=False）；
//   - 字典键排序（含嵌套）。
//
// 已知边界（极罕见，工具入参基本不触发，标注备查）：
//   - LLM 入参经 JSON 反序列化后数字统一是 float64；整数值（如 3.0）按 "3"
//     输出，与 Python int 一致；但若原文是字面浮点 "2.0"，Python 输出 "2.0"
//     而此处输出 "2"。
//   - 浮点用最短往返表示，指数形式与 Python repr 绝大多数一致。
func PyDumps(v interface{}) string {
	var sb strings.Builder
	encodeValue(&sb, v)
	return sb.String()
}

func encodeValue(sb *strings.Builder, v interface{}) {
	switch val := v.(type) {
	case nil:
		sb.WriteString("null")
	case bool:
		if val {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
	case string:
		encodeString(sb, val)
	case int:
		sb.WriteString(strconv.FormatInt(int64(val), 10))
	case int64:
		sb.WriteString(strconv.FormatInt(val, 10))
	case int32:
		sb.WriteString(strconv.FormatInt(int64(val), 10))
	case float64:
		sb.WriteString(formatFloat(val))
	case float32:
		sb.WriteString(formatFloat(float64(val)))
	case map[string]interface{}:
		encodeMap(sb, val)
	case []interface{}:
		encodeSlice(sb, val)
	default:
		// 受控输入（JSON 标准类型）不会走到这里；兜底按 Python str() 近似。
		encodeString(sb, fmt.Sprintf("%v", val))
	}
}

func encodeMap(sb *strings.Builder, m map[string]interface{}) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys) // 对应 sort_keys=True
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteString(", ") // 元素分隔符（带空格）
		}
		encodeString(sb, k)
		sb.WriteString(": ") // 键值分隔符（带空格）
		encodeValue(sb, m[k])
	}
	sb.WriteByte('}')
}

func encodeSlice(sb *strings.Builder, s []interface{}) {
	sb.WriteByte('[')
	for i, item := range s {
		if i > 0 {
			sb.WriteString(", ")
		}
		encodeValue(sb, item)
	}
	sb.WriteByte(']')
}

// encodeString 复刻 Python json 在 ensure_ascii=False 下的字符串转义：
// 仅转义 " \ 与控制字符；不转义 <、>、&、/ 与非 ASCII。
func encodeString(sb *strings.Builder, s string) {
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		case '\b':
			sb.WriteString(`\b`)
		case '\f':
			sb.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(sb, `\u%04x`, r)
			} else {
				sb.WriteRune(r)
			}
		}
	}
	sb.WriteByte('"')
}

// formatFloat 对整数值的浮点输出整数形式（与 Python LLM 入参里的 int 一致），
// 其余用最短往返表示。
func formatFloat(f float64) string {
	if !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
