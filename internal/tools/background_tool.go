package tools

import "atlas/internal/loopctl"

// BackgroundRunner 抽象后台任务执行器（managers.BackgroundManager 满足）。
// 用接口注入，避免 tools→managers 循环依赖（managers 已 import tools）。
type BackgroundRunner interface {
	Run(command string, timeout int) string
	Check(tid string) string
}

// RegisterBackgroundTools 注册 background_run / check_background 工具。
func RegisterBackgroundTools(d *Dispatcher, bg BackgroundRunner) {
	d.Register(&funcTool{
		name: "background_run",
		schema: schema("background_run", "Run command in background thread.",
			map[string]interface{}{"command": strProp(), "timeout": intProp()}, "command"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			command, _ := in["command"].(string)
			timeout := 120
			if t, ok := toInt(in["timeout"]); ok && t > 0 {
				timeout = t
			}
			return &loopctl.ToolResult{Content: bg.Run(command, timeout), Changed: true, Done: true}
		},
	})
	d.Register(&funcTool{
		name: "check_background",
		schema: schema("check_background", "Check background task status.",
			map[string]interface{}{"task_id": strProp()}),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			tid, _ := in["task_id"].(string)
			return &loopctl.ToolResult{Content: bg.Check(tid), Changed: false, Done: true}
		},
	})
}
