package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"atlas/internal/imageutil"
	"atlas/internal/loopctl"
	"atlas/internal/pathutil"
)

// RegisterBaseTools 注册 base 工具集（对标 Python tools/base_tools.py）到分发器。
func RegisterBaseTools(d *Dispatcher, workDir string) {
	d.Register(&bashTool{workDir: workDir})
	d.Register(&readFileTool{workDir: workDir})
	d.Register(&writeFileTool{workDir: workDir})
	d.Register(&editFileTool{workDir: workDir})
	d.Register(&readImageTool{workDir: workDir})
}

// ---- bash ----

type bashTool struct{ workDir string }

func (t *bashTool) Name() string { return "bash" }

func (t *bashTool) Schema() map[string]interface{} {
	return map[string]interface{}{
		"name": "bash", "description": "Run a shell command.",
		"input_schema": map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{"command": map[string]interface{}{"type": "string"}},
			"required":   []string{"command"},
		},
	}
}

func (t *bashTool) Run(input map[string]interface{}) *loopctl.ToolResult {
	command, _ := input["command"].(string)

	// 危险命令黑名单（对齐 Python run_bash）
	for _, d := range []string{"rm -rf /", "sudo", "shutdown", "reboot", "> /dev/"} {
		if strings.Contains(command, d) {
			return &loopctl.ToolResult{Content: "错误: 危险命令被阻止", Changed: false, Done: true, Error: true}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.Dir = t.workDir
	outBytes, err := cmd.CombinedOutput()

	if ctx.Err() == context.DeadlineExceeded {
		return &loopctl.ToolResult{Content: "错误: 超时 (120秒)", Changed: false, Done: false, Error: true}
	}
	// 命令 exit 非 0（ExitError）不算错误：Python subprocess 未 check=True，照样返回输出。
	// 仅当启动失败（命令找不到等，非 ExitError）且无输出时报错。
	if err != nil {
		if _, isExit := err.(*exec.ExitError); !isExit {
			return &loopctl.ToolResult{Content: fmt.Sprintf("错误: %v", err), Changed: false, Done: false, Error: true}
		}
	}

	// TODO(P2): Windows cmd 输出为 GBK，需用 golang.org/x/text 解码为 UTF-8（对应 Python encoding_utils）。
	out := strings.TrimSpace(string(outBytes))
	if out == "" {
		out = "(无输出)"
	}
	return &loopctl.ToolResult{Content: truncateRunes(out, 50000), Changed: true, Done: true}
}

// ---- read_file ----

type readFileTool struct{ workDir string }

func (t *readFileTool) Name() string { return "read_file" }

func (t *readFileTool) Schema() map[string]interface{} {
	return map[string]interface{}{
		"name": "read_file", "description": "Read file contents.",
		"input_schema": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":  map[string]interface{}{"type": "string"},
				"limit": map[string]interface{}{"type": "integer"},
			},
			"required": []string{"path"},
		},
	}
}

func (t *readFileTool) Run(input map[string]interface{}) *loopctl.ToolResult {
	path, _ := input["path"].(string)
	fp, err := pathutil.SafePath(t.workDir, path)
	if err != nil {
		return errResult("错误: %v", err)
	}
	content, err := os.ReadFile(fp)
	if err != nil {
		return errResult("错误: %v", err)
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if limit, ok := toInt(input["limit"]); ok && limit > 0 && limit < len(lines) {
		remaining := len(lines) - limit
		kept := append(lines[:limit:limit], fmt.Sprintf("... (还有 %d 行)", remaining))
		lines = kept
	}
	joined := truncateRunes(strings.Join(lines, "\n"), 50000)
	return &loopctl.ToolResult{Content: joined, Changed: false, Done: true}
}

// ---- write_file ----

type writeFileTool struct{ workDir string }

func (t *writeFileTool) Name() string { return "write_file" }

func (t *writeFileTool) Schema() map[string]interface{} {
	return map[string]interface{}{
		"name": "write_file", "description": "Write content to file.",
		"input_schema": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":    map[string]interface{}{"type": "string"},
				"content": map[string]interface{}{"type": "string"},
			},
			"required": []string{"path", "content"},
		},
	}
}

func (t *writeFileTool) Run(input map[string]interface{}) *loopctl.ToolResult {
	path, _ := input["path"].(string)
	content, _ := input["content"].(string)
	fp, err := pathutil.SafePath(t.workDir, path)
	if err != nil {
		return errResult("错误: %v", err)
	}
	if existing, err := os.ReadFile(fp); err == nil && string(existing) == content {
		return &loopctl.ToolResult{Content: fmt.Sprintf("文件 %s 内容未变化", path), Changed: false, Done: true}
	}
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return errResult("错误: %v", err)
	}
	if err := os.WriteFile(fp, []byte(content), 0o644); err != nil {
		return errResult("错误: %v", err)
	}
	// 与 Python 一致：len(str) 是字符数（即便文案写"字节"）
	return &loopctl.ToolResult{Content: fmt.Sprintf("已写入 %d 字节到 %s", utf8.RuneCountInString(content), path), Changed: true, Done: true}
}

// ---- edit_file ----

type editFileTool struct{ workDir string }

func (t *editFileTool) Name() string { return "edit_file" }

func (t *editFileTool) Schema() map[string]interface{} {
	return map[string]interface{}{
		"name": "edit_file", "description": "Replace exact text in file.",
		"input_schema": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":     map[string]interface{}{"type": "string"},
				"old_text": map[string]interface{}{"type": "string"},
				"new_text": map[string]interface{}{"type": "string"},
			},
			"required": []string{"path", "old_text", "new_text"},
		},
	}
}

func (t *editFileTool) Run(input map[string]interface{}) *loopctl.ToolResult {
	path, _ := input["path"].(string)
	oldText, _ := input["old_text"].(string)
	newText, _ := input["new_text"].(string)
	fp, err := pathutil.SafePath(t.workDir, path)
	if err != nil {
		return errResult("错误: %v", err)
	}
	content, err := os.ReadFile(fp)
	if err != nil {
		return errResult("错误: %v", err)
	}
	c := string(content)
	if !strings.Contains(c, oldText) {
		// 注意：Python 此分支 done=True（区别于其他 error 的 done=False）
		return &loopctl.ToolResult{Content: fmt.Sprintf("错误: 在 %s 中找不到指定文本", path), Changed: false, Done: true, Error: true}
	}
	updated := strings.Replace(c, oldText, newText, 1)
	if updated == c {
		return &loopctl.ToolResult{Content: fmt.Sprintf("文件 %s 无变化", path), Changed: false, Done: true}
	}
	if err := os.WriteFile(fp, []byte(updated), 0o644); err != nil {
		return errResult("错误: %v", err)
	}
	return &loopctl.ToolResult{Content: fmt.Sprintf("已编辑 %s", path), Changed: true, Done: true}
}

// ---- read_image ----

type readImageTool struct{ workDir string }

func (t *readImageTool) Name() string { return "read_image" }

func (t *readImageTool) Schema() map[string]interface{} {
	return map[string]interface{}{
		"name": "read_image", "description": "Load a local image (PNG/JPEG/WEBP/GIF) so the model can see it. Use for screenshots, diagrams, or any visual the user asked about.",
		"input_schema": map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{"path": map[string]interface{}{"type": "string"}},
			"required":   []string{"path"},
		},
	}
}

func (t *readImageTool) Run(input map[string]interface{}) *loopctl.ToolResult {
	path, _ := input["path"].(string)
	block, size, mediaType, err := imageutil.FileToImageBlock(t.workDir, path)
	if err != nil {
		return &loopctl.ToolResult{Content: fmt.Sprintf("错误: %v", err), Changed: false, Done: true, Error: true}
	}
	return &loopctl.ToolResult{
		Content:  fmt.Sprintf("已加载图片 %s（%s, ~%dB），见下方 image block。", path, mediaType, size),
		Changed:  false,
		Done:     true,
		Metadata: map[string]interface{}{"sidecar_blocks": []map[string]interface{}{block}},
	}
}

// ---- 辅助 ----

// errResult 构造标准错误结果（changed=false, done=false, error=true）。
func errResult(format string, a ...interface{}) *loopctl.ToolResult {
	return &loopctl.ToolResult{Content: fmt.Sprintf(format, a...), Changed: false, Done: false, Error: true}
}

// truncateRunes 按 rune（字符）截断到 n，对齐 Python str[:n]（中文安全，无省略号）。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// toInt 把 JSON 数字（反序列化后是 float64）转 int。
func toInt(v interface{}) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	}
	return 0, false
}
