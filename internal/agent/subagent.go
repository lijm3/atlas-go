// Package agent 是 Agent 主循环 + 子 Agent（对标 Python agents/main_agent.py + subagent.py）。
package agent

import (
	"fmt"
	"strings"

	"atlas/internal/config"
	"atlas/internal/llm"
	"atlas/internal/loopctl"
	"atlas/internal/tools"
)

// subMaxRounds 是子 Agent 内循环硬上限（对标 Python SUB_MAX_ROUNDS=30）。
const subMaxRounds = 30

const sysPromptExplore = "You are a subagent in read-only Explore mode. " +
	"You have ONLY read tools (bash, read_file, ssh_exec, ssh_read, ssh_list_hosts, git_* read). " +
	"DO NOT attempt to write or edit files. " +
	"Be concise: gather facts, then summarize findings in the final message. " +
	"Stop calling tools once you have enough information to answer. " +
	"For remote hosts: call ssh_list_hosts first to see registered names."

const sysPromptGeneral = "You are a subagent in general-purpose mode with read AND write tools " +
	"(bash, read_file, write_file, edit_file, ssh_*, git_* read + add/commit/stash/branch). " +
	"Complete the task efficiently and summarize what you did in the final message. " +
	"Stop calling tools once the task is done. " +
	"For remote hosts: call ssh_list_hosts first to see registered names."

// subagentDispatcher 构造子 Agent 的工具集（独立 Dispatcher + CoreTools 精确白名单）。
// CoreTools 非空 → 仅放行列表内工具；EnableGit/SSH=false → 未列出的 git_/ssh_ 被挡。
// 这样精确复刻 Python subagent 的工具子集（如 git 只给 add/commit/stash/branch_create）。
func subagentDispatcher(workDir string, generalPurpose bool) *tools.Dispatcher {
	core := []string{
		"bash", "read_file", // read_image 待 image_utils 迁移（本轮略）
		"ssh_exec", "ssh_read", "ssh_list_hosts",
		"git_status", "git_current_branch", "git_diff", "git_log", "git_show",
		"git_blame", "git_branch_list", "git_remote_list", "git_tag_list",
	}
	if generalPurpose {
		core = append(core,
			"write_file", "edit_file",
			"ssh_write", "ssh_upload", "ssh_download",
			"git_add", "git_commit", "git_stash_save", "git_stash_list", "git_stash_pop", "git_branch_create",
		)
	}
	d := tools.NewDispatcher(&tools.RoleProfile{CoreTools: core})
	tools.RegisterBaseTools(d, workDir)
	tools.RegisterGitTools(d, workDir)
	tools.RegisterSSHTools(d, workDir)
	return d
}

// RunSubagent 派生子 Agent 执行隔离任务，返回工作摘要（对标 Python run_subagent）。
// 30 轮硬上限 + LoopDetector + ProgressTracker，无 BudgetController（短任务）。
// TODO(P4)：钩子（PreToolUse/PostToolUse/SubagentStop/GuardTriggered）。
func RunSubagent(prompt, agentType, workDir string, client llmCaller, cfg *config.Config) string {
	generalPurpose := agentType != "Explore"
	sysPrompt := sysPromptExplore
	if generalPurpose {
		sysPrompt = sysPromptGeneral
	}
	d := subagentDispatcher(workDir, generalPurpose)
	toolSchemas := d.Schemas()

	loopDetector := loopctl.NewLoopDetector(cfg.LoopDetectionWindow, cfg.LoopDetectionThreshold)
	progressTracker := loopctl.NewProgressTracker(cfg.ProgressWindow, cfg.ProgressSimilarityThreshold)

	subMsgs := []map[string]interface{}{{"role": "user", "content": prompt}}
	var resp *llm.Message
	forcedStop := ""
	outcome := ""

	for round := 0; round < subMaxRounds; round++ {
		r, err := client.CallAPI(subMsgs, &llm.CallOptions{System: sysPrompt, Tools: toolSchemas, MaxTokens: 8000})
		if err != nil {
			outcome = fmt.Sprintf("(subagent LLM error: %v)", err)
			break
		}
		resp = r
		subMsgs = append(subMsgs, map[string]interface{}{"role": "assistant", "content": resp.Content})

		if resp.StopReason != "tool_use" {
			break
		}

		// 防护 1：重复调用检测
		loopHit := false
		for _, block := range resp.Content {
			if block.Type == "tool_use" && loopDetector.AddCall(block.Name, block.Input) {
				forcedStop = "Loop detected: " + block.Name
				loopHit = true
				break
			}
		}
		if loopHit {
			break
		}

		// 执行工具（每个 block recover 兜底，错误转 tool_result 反馈给 LLM）
		results := []map[string]interface{}{}
		for _, block := range resp.Content {
			if block.Type != "tool_use" {
				continue
			}
			results = append(results, map[string]interface{}{
				"type":        "tool_result",
				"tool_use_id": block.ID,
				"content":     executeSubTool(d, block),
			})
		}
		subMsgs = append(subMsgs, map[string]interface{}{"role": "user", "content": results})

		// 防护 2：无进展检测
		if progressTracker.AddResult(results) {
			forcedStop = "No progress detected in recent rounds"
			break
		}
	}

	// 触发防护 → 无工具最终总结（不污染 subMsgs）
	if outcome == "" && forcedStop != "" && resp != nil {
		guard := map[string]interface{}{
			"role": "user",
			"content": "<loop-guard>\nStop tool usage. Reason: " + forcedStop +
				". Provide a concise final summary of what was found/done.\n</loop-guard>",
		}
		msgs := append(append([]map[string]interface{}{}, subMsgs...), guard)
		if final, err := client.CallAPI(msgs, &llm.CallOptions{System: sysPrompt, MaxTokens: 800}); err == nil && final != nil {
			if text := extractText(final.Content); strings.TrimSpace(text) != "" {
				outcome = text
			}
		}
		if outcome == "" {
			outcome = "(subagent stopped: " + forcedStop + ")"
		}
	}

	// 提取最终摘要
	if outcome == "" {
		if resp != nil {
			if outcome = extractText(resp.Content); outcome == "" {
				outcome = "(no summary)"
			}
		} else {
			outcome = "(subagent failed)"
		}
	}
	return outcome
}

// executeSubTool 执行一个子 Agent 工具调用，返回 ToLLMFormat 结果（recover 兜底）。
func executeSubTool(d *tools.Dispatcher, block llm.ContentBlock) (out interface{}) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Sprintf("Tool %s failed: %v", block.Name, r)
		}
	}()
	handler := d.Handler(block.Name)
	if handler == nil {
		return "Unknown tool: " + block.Name
	}
	return handler.Run(block.Input).ToLLMFormat()
}

// extractText 拼接 content 里所有 text block 的文本。
func extractText(blocks []llm.ContentBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}
