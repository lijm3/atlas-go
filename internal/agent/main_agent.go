package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"atlas/internal/compress"
	"atlas/internal/config"
	"atlas/internal/hook"
	"atlas/internal/llm"
	"atlas/internal/loopctl"
	"atlas/internal/store"
	"atlas/internal/tools"
)

// maxEmptyRetries 是空响应注入重试上限（对标 Python MAX_EMPTY_RETRIES=2）。
const maxEmptyRetries = 2

// llmCaller 抽象 LLM 调用，便于主循环单测注入 mock（*llm.Client 满足此接口）。
type llmCaller interface {
	CallAPI(messages []map[string]interface{}, opts *llm.CallOptions) (*llm.Message, error)
}

// BackgroundDrainer 抽象后台通知排空（P4 由 BackgroundManager 实现；本轮可为 nil）。
type BackgroundDrainer interface {
	Drain() []map[string]interface{} // 每条 {task_id, status, result}
}

// MainAgent 是主 Agent（对标 Python agents/main_agent.py::MainAgent）。
type MainAgent struct {
	client        llmCaller
	dispatcher    *tools.Dispatcher
	systemPrompt  string
	bus           *store.Store
	todoMgr       *tools.TodoManager
	transcriptDir string
	cfg           *config.Config
	bgDrainer     BackgroundDrainer // 可为 nil（P4 接 BackgroundManager）

	loopDetector    *loopctl.LoopDetector
	progressTracker *loopctl.ProgressTracker
}

// NewMainAgent 装配主 Agent。bgDrainer 可传 nil（本轮无 background）。
func NewMainAgent(client llmCaller, dispatcher *tools.Dispatcher, systemPrompt string,
	bus *store.Store, todoMgr *tools.TodoManager, transcriptDir string,
	cfg *config.Config, bgDrainer BackgroundDrainer) *MainAgent {
	return &MainAgent{
		client: client, dispatcher: dispatcher, systemPrompt: systemPrompt,
		bus: bus, todoMgr: todoMgr, transcriptDir: transcriptDir, cfg: cfg, bgDrainer: bgDrainer,
	}
}

// LoopGuardTail 生成所有角色共享的循环防护提示尾巴（对标 Python LOOP_GUARD_PROMPT_TAIL）。
func LoopGuardTail(cfg *config.Config) string {
	return fmt.Sprintf(`
CRITICAL LOOP PREVENTION RULES:
1. Maximum %d tool-calling rounds per request.
2. Maximum %d total tool calls per request.
3. Maximum %d tool calls in one round.
4. If tool returns NO_CHANGE twice, avoid repeating same call.
5. If no progress after several rounds, conclude with summary.
6. Approaching limits: prioritize final answer over more exploration.
`, cfg.MaxAgentRounds, cfg.MaxToolCalls, cfg.MaxToolCallsPerRound)
}

// AgentLoop 主循环（逐字复刻 Python agent_loop 的四道闸门 + 预处理顺序）。
// 返回更新后的消息历史。
func (a *MainAgent) AgentLoop(messages []map[string]interface{}) []map[string]interface{} {
	roundsWithoutTodo := 0
	totalToolCalls := 0
	rounds := 0
	emptyRetries := 0
	budget := loopctl.NewBudgetController(a.cfg.WallClockTimeout, a.cfg.TokenBudget)

	// 每个 turn 重建循环检测状态（语义是"单次请求内的循环防护"，对齐 Python）
	a.loopDetector = loopctl.NewLoopDetector(a.cfg.LoopDetectionWindow, a.cfg.LoopDetectionThreshold)
	a.progressTracker = loopctl.NewProgressTracker(a.cfg.ProgressWindow, a.cfg.ProgressSimilarityThreshold)

	for {
		rounds++
		// 闸门 1：硬上限（轮次 / 工具总数）
		if rounds > a.cfg.MaxAgentRounds {
			return a.forceConclusion(messages, fmt.Sprintf("Maximum rounds reached (%d)", a.cfg.MaxAgentRounds))
		}
		if totalToolCalls >= a.cfg.MaxToolCalls {
			return a.forceConclusion(messages, fmt.Sprintf("Maximum tool calls reached (%d)", a.cfg.MaxToolCalls))
		}
		// 闸门 2a：wall-clock 超时
		if timeout, msg := budget.CheckTimeout(); timeout {
			return a.forceConclusion(messages, msg)
		}

		// 预处理（微压缩 → 自动压缩 → 排空后台 → 排空收件箱）
		messages = a.preprocess(messages)

		// 闸门 2b：token 预算
		if over, msg := budget.CheckTokenBudget(compress.EstimateTokens(messages)); over {
			return a.forceConclusion(messages, msg)
		}

		// LLM 调用
		resp, err := a.client.CallAPI(messages, &llm.CallOptions{
			System: a.systemPrompt, Tools: a.dispatcher.Schemas(), MaxTokens: 8000,
		})
		if err != nil {
			return a.forceConclusion(messages, fmt.Sprintf("LLM error: %v", err))
		}
		messages = append(messages, map[string]interface{}{"role": "assistant", "content": resp.Content})

		// 空响应兜底（对齐 Python MAX_EMPTY_RETRIES）
		if len(resp.Content) == 0 && resp.StopReason != "tool_use" {
			messages = messages[:len(messages)-1] // 撤掉空 assistant
			if emptyRetries < maxEmptyRetries {
				emptyRetries++
				messages = append(messages, map[string]interface{}{
					"role":    "user",
					"content": "<empty-response-recovery>\nYour previous response was empty. Please answer the user's latest message directly, or call a tool if needed.\n</empty-response-recovery>",
				})
				continue
			}
			messages = append(messages, map[string]interface{}{
				"role":    "assistant",
				"content": []interface{}{map[string]interface{}{"type": "text", "text": "（模型返回了空响应，请重新提问或换种问法。）"}},
			})
			return messages
		}
		emptyRetries = 0

		// 不再调工具 → 退出
		if resp.StopReason != "tool_use" {
			return messages
		}

		// 闸门 1c：每轮工具数上限
		var toolCalls []llm.ContentBlock
		for _, b := range resp.Content {
			if b.Type == "tool_use" {
				toolCalls = append(toolCalls, b)
			}
		}
		if len(toolCalls) > a.cfg.MaxToolCallsPerRound {
			return a.forceConclusion(messages,
				fmt.Sprintf("Too many tool calls in one round (%d > %d)", len(toolCalls), a.cfg.MaxToolCallsPerRound))
		}

		// 闸门 3：重复调用检测
		for _, tc := range toolCalls {
			if a.loopDetector.AddCall(tc.Name, tc.Input) {
				return a.forceConclusion(messages, "Loop detected: "+tc.Name)
			}
		}

		// 执行工具（rounds 1-based，喂给钩子的 HOOK_ROUND，对齐 Python _execute_tools(response, rounds)）
		results, usedTodo, manualCompress := a.executeTools(resp, rounds)
		totalToolCalls += len(toolCalls)

		// 闸门 4：无进展检测
		if a.progressTracker.AddResult(results) {
			return a.forceConclusion(messages, "No progress detected in recent rounds")
		}

		// Todo 提醒
		if usedTodo {
			roundsWithoutTodo = 0
		} else {
			roundsWithoutTodo++
		}
		if a.todoMgr.HasOpenItems() && roundsWithoutTodo >= 3 {
			results = append(results, map[string]interface{}{"type": "text", "text": "<reminder>Update your todos.</reminder>"})
		}

		messages = append(messages, map[string]interface{}{"role": "user", "content": results})

		// compress 特例：本轮调过 compress → 立即 auto_compact 并结束本轮
		if manualCompress {
			messages = compress.AutoCompact(messages, a.client, a.transcriptDir)
			return messages
		}
	}
}

// preprocess 预处理（对齐 Python _preprocess 顺序）：微压缩 → 超阈值自动压缩 →
// 排空后台通知 → 排空 lead 收件箱。
func (a *MainAgent) preprocess(messages []map[string]interface{}) []map[string]interface{} {
	compress.Microcompact(messages)
	if compress.EstimateTokens(messages) > a.cfg.TokenThreshold {
		messages = compress.AutoCompact(messages, a.client, a.transcriptDir)
	}

	if a.bgDrainer != nil {
		if notifs := a.bgDrainer.Drain(); len(notifs) > 0 {
			lines := make([]string, 0, len(notifs))
			for _, n := range notifs {
				lines = append(lines, fmt.Sprintf("[bg:%v] %v: %v", n["task_id"], n["status"], n["result"]))
			}
			messages = append(messages, map[string]interface{}{
				"role": "user", "content": "<background-results>\n" + strings.Join(lines, "\n") + "\n</background-results>",
			})
		}
	}

	if inbox, err := a.bus.ReadInbox("lead"); err == nil && len(inbox) > 0 {
		b, _ := json.MarshalIndent(inbox, "", "  ")
		messages = append(messages, map[string]interface{}{"role": "user", "content": "<inbox>" + string(b) + "</inbox>"})
	}
	return messages
}

// executeTools 执行本轮所有 tool_use（对齐 Python _execute_tools）。
// 返回 tool_result 列表、是否调过 TodoWrite、是否调过 compress。
func (a *MainAgent) executeTools(resp *llm.Message, round int) (results []map[string]interface{}, usedTodo, manualCompress bool) {
	results = []map[string]interface{}{}
	callIndex := 0
	for _, block := range resp.Content {
		if block.Type != "tool_use" {
			continue
		}
		if block.Name == "compress" {
			manualCompress = true
		}
		input := block.Input
		pre := hook.FireHook(hook.PreToolUse, hook.HookContext{
			AgentRole: "lead", CWD: a.cfg.WorkDir, ToolName: block.Name, ToolInput: input, Round: round, CallIndex: callIndex,
		})
		if pre.UpdatedInput != nil {
			input = pre.UpdatedInput
		}
		if pre.Blocked {
			results = append(results, map[string]interface{}{
				"type": "tool_result", "tool_use_id": block.ID, "content": "Blocked by hook: " + pre.BlockReason,
			})
			callIndex++
			continue
		}
		for _, msg := range pre.Messages {
			results = append(results, map[string]interface{}{"type": "text", "text": msg})
		}

		start := time.Now()
		result := a.runToolResult(block.Name, input)
		content := result.ToLLMFormat()
		results = append(results, map[string]interface{}{
			"type": "tool_result", "tool_use_id": block.ID, "content": content,
		})
		if sidecar, ok := result.Metadata["sidecar_blocks"]; ok {
			if blocks, ok := sidecar.([]map[string]interface{}); ok {
				results = append(results, blocks...)
			}
		}

		post := hook.FireHook(hook.PostToolUse, hook.HookContext{
			AgentRole: "lead", CWD: a.cfg.WorkDir, ToolName: block.Name, ToolInput: input, Round: round, CallIndex: callIndex,
			ToolOutputText: hook.StringifyToolOutput(content), ToolOutputStatus: hook.ExtractToolStatus(result), DurationMS: time.Since(start).Milliseconds(),
		})
		for _, msg := range post.Messages {
			results = append(results, map[string]interface{}{"type": "text", "text": msg})
		}
		if block.Name == "TodoWrite" {
			usedTodo = true
		}
		callIndex++
	}
	return
}

// runToolResult 执行工具并 recover 兜底，始终返回 ToolResult。
func (a *MainAgent) runToolResult(name string, input map[string]interface{}) (out *loopctl.ToolResult) {
	defer func() {
		if r := recover(); r != nil {
			out = &loopctl.ToolResult{Content: fmt.Sprintf("Error: %v", r), Changed: false, Done: false, Error: true}
		}
	}()
	if handler := a.dispatcher.Handler(name); handler != nil {
		return handler.Run(input)
	}
	return &loopctl.ToolResult{Content: "Unknown tool: " + name, Changed: false, Done: true, Error: true}
}

// runToolSafe 执行工具并 recover 兜底（异常转字符串反馈给 LLM）。
func (a *MainAgent) runToolSafe(h tools.Tool, input map[string]interface{}) (out interface{}) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Sprintf("Error: %v", r)
		}
	}()
	return h.Run(input).ToLLMFormat()
}

// forceConclusion 强制收敛（对齐 Python _force_conclusion）：临时拼 <loop-guard>
// （不写入持久 history）、禁用工具、逼出最终答复，仅把最终答复写入 messages。
func (a *MainAgent) forceConclusion(messages []map[string]interface{}, reason string) []map[string]interface{} {
	hook.FireHook(hook.GuardTriggered, hook.HookContext{
		AgentRole: "lead", CWD: a.cfg.WorkDir, GuardReason: reason, GuardMetric: guardMetric(reason),
	})
	guard := map[string]interface{}{
		"role": "user",
		"content": "<loop-guard>\nStop tool usage now. Reason: " + reason +
			".\nProvide final concise answer with what was done, current status, and next action.\n</loop-guard>",
	}
	msgs := append(append([]map[string]interface{}{}, messages...), guard)
	final, err := a.client.CallAPI(msgs, &llm.CallOptions{System: a.systemPrompt, MaxTokens: 1200})
	if err != nil || final == nil {
		return append(messages, map[string]interface{}{
			"role":    "assistant",
			"content": []interface{}{map[string]interface{}{"type": "text", "text": "（已触发循环防护：" + reason + "）"}},
		})
	}
	return append(messages, map[string]interface{}{"role": "assistant", "content": final.Content})
}

func guardMetric(reason string) string {
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "maximum rounds"):
		return "max_rounds"
	case strings.Contains(lower, "maximum tool calls"):
		return "max_tool_calls"
	case strings.Contains(lower, "too many tool calls"):
		return "tool_calls_per_round"
	case strings.Contains(lower, "wall") || strings.Contains(lower, "timeout"):
		return "wall_clock"
	case strings.Contains(lower, "token"):
		return "token_budget"
	case strings.Contains(lower, "loop detected"):
		return "loop_detected"
	case strings.Contains(lower, "no progress"):
		return "no_progress"
	default:
		return "other"
	}
}
