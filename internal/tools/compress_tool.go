package tools

import "atlas/internal/loopctl"

// RegisterCompressTool 注册 compress 工具。这是个特例：handler 只回字符串提示，
// 真正的压缩动作由主循环检测到 name=="compress" 后调用 compress.AutoCompact 执行
// （对标 Python ToolDispatcher 的 "compress": lambda: "Compressing..." + MainAgent
// 的 manual_compress 捕获）。
func RegisterCompressTool(d *Dispatcher) {
	d.Register(&funcTool{
		name:   "compress",
		schema: schema("compress", "Manually compress conversation context.", map[string]interface{}{}),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			return &loopctl.ToolResult{Content: "Compressing...", Changed: false, Done: true}
		},
	})
}
