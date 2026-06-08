package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"atlas/internal/loopctl"
	"atlas/internal/pathutil"
)

// funcTool 是把「schema + 闭包」适配成 Tool 的轻量适配器，
// 让 git/ssh 这种工具多的模块不必为每个工具写一个 struct。
type funcTool struct {
	name   string
	schema map[string]interface{}
	run    func(input map[string]interface{}) *loopctl.ToolResult
}

func (f *funcTool) Name() string                                          { return f.name }
func (f *funcTool) Schema() map[string]interface{}                        { return f.schema }
func (f *funcTool) Run(in map[string]interface{}) *loopctl.ToolResult     { return f.run(in) }

// schema 是构造 Anthropic tool 定义的小助手。
func schema(name, desc string, props map[string]interface{}, required ...string) map[string]interface{} {
	in := map[string]interface{}{"type": "object", "properties": props}
	if len(required) > 0 {
		in["required"] = required
	}
	return map[string]interface{}{"name": name, "description": desc, "input_schema": in}
}

func strProp() map[string]interface{}  { return map[string]interface{}{"type": "string"} }
func intProp() map[string]interface{}  { return map[string]interface{}{"type": "integer"} }
func boolProp() map[string]interface{} { return map[string]interface{}{"type": "boolean"} }

// ============================================================
// git 受控基建（对标 Python git_tools 的私有辅助）
// ============================================================

var branchNameRe = regexp.MustCompile(`^[A-Za-z0-9._\-/]{1,128}$`)

const gitDefaultTimeout = 30 * time.Second

// gitContext 持有 git 工具共享状态：工作目录 + git-repo 检测缓存。
type gitContext struct {
	workDir   string
	mu        sync.Mutex
	repoCache int // 0=未知, 1=是, -1=否
}

// run 统一的 git 调用入口：args 列表形式，不走 shell。
// 返回 stdout、stderr、退出码；err 非 nil 表示启动失败（git 不在 PATH 等）。
func (g *gitContext) run(args []string, timeout time.Duration) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.workDir
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return stdout.String(), stderr.String(), ee.ExitCode(), nil // exit 非0 不算执行错误
		}
		return stdout.String(), stderr.String(), -1, err // 启动失败
	}
	return stdout.String(), stderr.String(), 0, nil
}

// assertInRepo 检查 workDir 是否 git 仓库（结果缓存）。nil=放行，非 nil=ERROR。
func (g *gitContext) assertInRepo() *loopctl.ToolResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch g.repoCache {
	case 1:
		return nil
	case -1:
		return gitErr("not a git repository at %s", g.workDir)
	}
	stdout, _, code, err := g.run([]string{"rev-parse", "--is-inside-work-tree"}, 5*time.Second)
	if err != nil {
		g.repoCache = -1
		return gitErr("git binary not found in PATH")
	}
	if code == 0 && strings.TrimSpace(stdout) == "true" {
		g.repoCache = 1
		return nil
	}
	g.repoCache = -1
	return gitErr("not a git repository at %s", g.workDir)
}

// safePathspec 每个 path 过 SafePath，禁 pathspec magic（: 前缀），转仓库相对 posix 路径。
func (g *gitContext) safePathspec(paths []string) ([]string, error) {
	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			return nil, fmt.Errorf("无效的 pathspec: %q", p)
		}
		if strings.HasPrefix(p, ":") {
			return nil, fmt.Errorf("pathspec magic 不被允许: %q", p)
		}
		resolved, err := pathutil.SafePath(g.workDir, p)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(g.workDir, resolved)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
		cleaned = append(cleaned, rel)
	}
	return cleaned, nil
}

func (g *gitContext) hasMergeConflict() bool {
	_, err := os.Stat(filepath.Join(g.workDir, ".git", "MERGE_HEAD"))
	return err == nil
}

// validateBranchName 返回 "" 表示合法，否则返回错误描述。
func validateBranchName(name string) string {
	if name == "" {
		return "分支名不能为空"
	}
	if !branchNameRe.MatchString(name) {
		return fmt.Sprintf("分支名含非法字符: %q（仅允许字母数字 . _ - /）", name)
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return fmt.Sprintf("分支名不能以 / 起止: %q", name)
	}
	if strings.Contains(name, "..") {
		return fmt.Sprintf("分支名不能含 ..: %q", name)
	}
	return ""
}

// gitErr 构造 git 风格的 ERROR ToolResult。
func gitErr(format string, a ...interface{}) *loopctl.ToolResult {
	return &loopctl.ToolResult{Content: "[ERROR] " + fmt.Sprintf(format, a...), Changed: false, Error: true}
}

// wrapGit 把 git 执行结果包成 ToolResult（对标 Python _wrap_git_result）。
// successContent 为 nil 时用 stdout；returncode!=0 → ERROR；stderr 非空追加 warning。
func wrapGit(stdout, stderr string, code int, changed, done bool, successContent *string) *loopctl.ToolResult {
	if code != 0 {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = strings.TrimSpace(stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("git exited with code %d", code)
		}
		return &loopctl.ToolResult{Content: msg, Changed: false, Error: true}
	}
	body := stdout
	if successContent != nil {
		body = *successContent
	}
	if s := strings.TrimSpace(stderr); s != "" {
		if body != "" {
			body = body + "\n[git warning]\n" + s
		} else {
			body = s
		}
	}
	if body == "" {
		body = "(no output)"
	}
	return &loopctl.ToolResult{Content: body, Changed: changed, Done: done}
}

// ============================================================
// 17 个 git 工具
// ============================================================

func (g *gitContext) gitStatus(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"status", "--porcelain=v2", "--branch"}, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitCurrentBranch(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"symbolic-ref", "--short", "HEAD"}, gitDefaultTimeout)
	if code == 0 {
		name := strings.TrimSpace(so)
		if name == "" {
			name = "HEAD"
		}
		return &loopctl.ToolResult{Content: name, Changed: false}
	}
	so2, _, code2, _ := g.run([]string{"rev-parse", "--short", "HEAD"}, gitDefaultTimeout)
	if code2 == 0 {
		return &loopctl.ToolResult{Content: fmt.Sprintf("HEAD (detached at %s)", strings.TrimSpace(so2)), Changed: false}
	}
	msg := strings.TrimSpace(se)
	if msg == "" {
		msg = "git failed"
	}
	return &loopctl.ToolResult{Content: msg, Changed: false, Error: true}
}

func (g *gitContext) gitDiff(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	args := []string{"diff"}
	if b, _ := in["staged"].(bool); b {
		args = append(args, "--cached")
	}
	if b, _ := in["stat"].(bool); b {
		args = append(args, "--stat")
	}
	if p, ok := in["path"].(string); ok && p != "" {
		clean, err := g.safePathspec([]string{p})
		if err != nil {
			return gitErr("%v", err)
		}
		args = append(args, "--")
		args = append(args, clean...)
	}
	so, se, code, _ := g.run(args, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitLog(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	limit := 20
	if v, ok := toInt(in["limit"]); ok {
		limit = v
	}
	if limit < 1 || limit > 500 {
		return gitErr("limit 必须是 1-500 之间的整数")
	}
	args := []string{"log", "--oneline", fmt.Sprintf("-n%d", limit)}
	if p, ok := in["path"].(string); ok && p != "" {
		clean, err := g.safePathspec([]string{p})
		if err != nil {
			return gitErr("%v", err)
		}
		args = append(args, "--")
		args = append(args, clean...)
	}
	so, se, code, _ := g.run(args, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitShow(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	ref, _ := in["ref"].(string)
	if ref == "" || strings.ContainsAny(ref, " \t\n;|&") {
		return gitErr("非法 ref: %q", ref)
	}
	args := []string{"show"}
	if b, _ := in["stat"].(bool); b {
		args = append(args, "--stat")
	}
	args = append(args, ref)
	so, se, code, _ := g.run(args, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitBlame(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	p, _ := in["path"].(string)
	clean, err := g.safePathspec([]string{p})
	if err != nil {
		return gitErr("%v", err)
	}
	args := []string{"blame"}
	ls, okS := toInt(in["line_start"])
	le, okE := toInt(in["line_end"])
	if okS && okE {
		if ls < 1 || le < ls {
			return gitErr("行范围非法")
		}
		args = append(args, "-L", fmt.Sprintf("%d,%d", ls, le))
	}
	args = append(args, "--", clean[0])
	so, se, code, _ := g.run(args, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitBranchList(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"branch", "-a"}, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitRemoteList(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"remote", "-v"}, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitTagList(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"tag", "--list"}, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitAdd(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	paths := toStringSlice(in["paths"])
	if len(paths) == 0 {
		return gitErr("paths 必须是非空列表")
	}
	clean, err := g.safePathspec(paths)
	if err != nil {
		return gitErr("%v", err)
	}
	so, se, code, _ := g.run(append([]string{"add", "--"}, clean...), gitDefaultTimeout)
	msg := "已 stage: " + strings.Join(clean, ", ")
	return wrapGit(so, se, code, true, false, &msg)
}

func (g *gitContext) gitUnstage(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	paths := toStringSlice(in["paths"])
	if len(paths) == 0 {
		return gitErr("paths 必须是非空列表")
	}
	clean, err := g.safePathspec(paths)
	if err != nil {
		return gitErr("%v", err)
	}
	so, se, code, _ := g.run(append([]string{"reset", "HEAD", "--"}, clean...), gitDefaultTimeout)
	msg := "已 unstage: " + strings.Join(clean, ", ")
	return wrapGit(so, se, code, true, false, &msg)
}

func (g *gitContext) gitCommit(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	message, _ := in["message"].(string)
	if len(strings.TrimSpace(message)) < 3 {
		return gitErr("commit message 必填且至少 3 个非空字符")
	}
	if g.hasMergeConflict() {
		return gitErr("检测到未解决的 merge 冲突（.git/MERGE_HEAD 存在），先用 bash 解决冲突")
	}
	// git diff --cached --quiet：退出 0 = 无 staged 改动
	_, _, checkCode, _ := g.run([]string{"diff", "--cached", "--quiet"}, gitDefaultTimeout)
	if checkCode == 0 {
		return gitErr("没有 staged 改动；先用 git_add")
	}
	so, se, code, _ := g.run([]string{"commit", "-m", message}, gitDefaultTimeout)
	if code != 0 {
		msg := strings.TrimSpace(se)
		if msg == "" {
			msg = strings.TrimSpace(so)
		}
		if msg == "" {
			msg = "commit 失败"
		}
		return &loopctl.ToolResult{Content: msg, Changed: false, Error: true}
	}
	h, _, hc, _ := g.run([]string{"log", "-1", "--oneline"}, gitDefaultTimeout)
	headLine := ""
	if hc == 0 {
		headLine = strings.TrimSpace(h)
	}
	out := strings.TrimSpace(so)
	body := out
	if headLine != "" {
		body = headLine + "\n" + out
	}
	if body == "" {
		body = "commit 成功"
	}
	return &loopctl.ToolResult{Content: body, Changed: true, Done: true}
}

func (g *gitContext) gitStashSave(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	message, _ := in["message"].(string)
	if len(strings.TrimSpace(message)) < 1 {
		return gitErr("stash message 必填")
	}
	so, se, code, _ := g.run([]string{"stash", "push", "-m", message}, gitDefaultTimeout)
	if code != 0 {
		msg := strings.TrimSpace(se)
		if msg == "" {
			msg = strings.TrimSpace(so)
		}
		if msg == "" {
			msg = "stash 失败"
		}
		return &loopctl.ToolResult{Content: msg, Changed: false, Error: true}
	}
	out := strings.TrimSpace(so)
	if strings.Contains(out, "No local changes") {
		return &loopctl.ToolResult{Content: out, Changed: false}
	}
	if out == "" {
		out = "已 stash"
	}
	return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
}

func (g *gitContext) gitStashList(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"stash", "list"}, gitDefaultTimeout)
	return wrapGit(so, se, code, false, false, nil)
}

func (g *gitContext) gitStashPop(map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	so, se, code, _ := g.run([]string{"stash", "pop"}, gitDefaultTimeout)
	if code != 0 {
		msg := strings.TrimSpace(se)
		if msg == "" {
			msg = strings.TrimSpace(so)
		}
		if msg == "" {
			msg = "stash pop 失败（可能有冲突）"
		}
		return &loopctl.ToolResult{Content: msg, Changed: false, Error: true}
	}
	out := strings.TrimSpace(so)
	if out == "" {
		out = "已 pop"
	}
	return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
}

func (g *gitContext) gitBranchCreate(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	name, _ := in["name"].(string)
	if msg := validateBranchName(name); msg != "" {
		return gitErr("%s", msg)
	}
	so, se, code, _ := g.run([]string{"checkout", "-b", name}, gitDefaultTimeout)
	if code != 0 {
		m := strings.TrimSpace(se)
		if m == "" {
			m = strings.TrimSpace(so)
		}
		if m == "" {
			m = "创建分支失败"
		}
		return &loopctl.ToolResult{Content: m, Changed: false, Error: true}
	}
	out := strings.TrimSpace(so)
	if out == "" {
		out = strings.TrimSpace(se)
	}
	if out == "" {
		out = "已创建并切换到 " + name
	}
	return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
}

func (g *gitContext) gitCheckoutBranch(in map[string]interface{}) *loopctl.ToolResult {
	if e := g.assertInRepo(); e != nil {
		return e
	}
	branch, _ := in["branch"].(string)
	if msg := validateBranchName(branch); msg != "" {
		return gitErr("%s", msg)
	}
	if branch == "-" {
		return gitErr("不支持 - 简写；明确写出分支名")
	}
	so, se, code, _ := g.run([]string{"checkout", branch}, gitDefaultTimeout)
	if code != 0 {
		m := strings.TrimSpace(se)
		if m == "" {
			m = strings.TrimSpace(so)
		}
		if m == "" {
			m = "切换分支失败"
		}
		return &loopctl.ToolResult{Content: m, Changed: false, Error: true}
	}
	out := strings.TrimSpace(so)
	if out == "" {
		out = strings.TrimSpace(se)
	}
	if out == "" {
		out = "已切到 " + branch
	}
	return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
}

// RegisterGitTools 注册全部 17 个 git 工具（对标 Python git_tools 导出函数）。
func RegisterGitTools(d *Dispatcher, workDir string) {
	g := &gitContext{workDir: workDir}
	reg := func(name, desc string, props map[string]interface{}, run func(map[string]interface{}) *loopctl.ToolResult, required ...string) {
		d.Register(&funcTool{name: name, schema: schema(name, desc, props, required...), run: run})
	}

	reg("git_status", "Show git status in porcelain v2 format with branch info.",
		map[string]interface{}{}, g.gitStatus)
	reg("git_current_branch", "Return current branch name; 'HEAD (detached at <sha>)' if detached.",
		map[string]interface{}{}, g.gitCurrentBranch)
	reg("git_diff", "Show git diff. staged=true for --cached; stat=true for summary; path optional.",
		map[string]interface{}{"staged": boolProp(), "stat": boolProp(), "path": strProp()}, g.gitDiff)
	reg("git_log", "Show commit log (oneline). limit defaults to 20 (max 500); path optional.",
		map[string]interface{}{"limit": intProp(), "path": strProp()}, g.gitLog)
	reg("git_show", "Show a commit's content. stat=true for summary only.",
		map[string]interface{}{"ref": strProp(), "stat": boolProp()}, g.gitShow, "ref")
	reg("git_blame", "Show line-level authorship of a file; optional line range.",
		map[string]interface{}{"path": strProp(), "line_start": intProp(), "line_end": intProp()}, g.gitBlame, "path")
	reg("git_branch_list", "List all local + remote branches.",
		map[string]interface{}{}, g.gitBranchList)
	reg("git_remote_list", "List configured remotes.",
		map[string]interface{}{}, g.gitRemoteList)
	reg("git_tag_list", "List all tags.",
		map[string]interface{}{}, g.gitTagList)
	reg("git_add", "Stage files. paths is a non-empty list; each goes through safe_path.",
		map[string]interface{}{"paths": map[string]interface{}{"type": "array", "items": strProp()}}, g.gitAdd, "paths")
	reg("git_unstage", "Unstage files (git reset HEAD -- <paths>).",
		map[string]interface{}{"paths": map[string]interface{}{"type": "array", "items": strProp()}}, g.gitUnstage, "paths")
	reg("git_commit", "Create a new commit from staged changes. Requires staged non-empty and message length >= 3. Does NOT amend; does NOT skip hooks.",
		map[string]interface{}{"message": strProp()}, g.gitCommit, "message")
	reg("git_stash_save", "git stash push -m <message>. Message is required.",
		map[string]interface{}{"message": strProp()}, g.gitStashSave, "message")
	reg("git_stash_list", "List all stashes.",
		map[string]interface{}{}, g.gitStashList)
	reg("git_stash_pop", "Pop the top stash. Returns error on conflict.",
		map[string]interface{}{}, g.gitStashPop)
	reg("git_branch_create", "Create and switch to a new branch from current HEAD.",
		map[string]interface{}{"name": strProp()}, g.gitBranchCreate, "name")
	reg("git_checkout_branch", "Switch to an existing branch. Refuses '-' shorthand and file paths.",
		map[string]interface{}{"branch": strProp()}, g.gitCheckoutBranch, "branch")
}

// toStringSlice 把 JSON 数组（[]interface{}）转 []string。
func toStringSlice(v interface{}) []string {
	arr, ok := v.([]interface{})
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
