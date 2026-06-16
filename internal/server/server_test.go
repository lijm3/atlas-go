package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"atlas/internal/config"
)

// newTestRuntime 构造一个隔离工作区（t.TempDir）的 Runtime。
// 不触发任何 LLM 调用，故无需 ANTHROPIC token；角色从编译期内嵌 RolesFS 回退加载
// （临时工作区无 roles/ 目录），同时验证 embed 路径可用。
func newTestRuntime(t *testing.T) *Runtime {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Load() // 复用 .env/默认值，仅把运行时目录改到隔离临时区
	cfg.WorkDir = dir
	cfg.DBPath = dir + "/.gena.db"
	cfg.TeamDir = dir + "/.team"
	cfg.SkillsDir = dir + "/skills"
	cfg.TranscriptDir = dir + "/.transcripts"

	rt, err := NewRuntime(cfg)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() {
		rt.TeamMgr.ShutdownAll()
		_ = rt.Store.Close() // 关 sqlite 句柄，否则 Windows 下 t.TempDir 清理失败
	})
	return rt
}

// newTestServer 在 newTestRuntime 之上包一层 httptest.Server。
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	rt := newTestRuntime(t)
	srv, err := New(rt)
	if err != nil {
		t.Fatalf("New(server): %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// getJSON 发 GET 并把响应体解成 map；返回状态码。
func getJSON(t *testing.T, ts *httptest.Server, path string) (int, map[string]interface{}) {
	t.Helper()
	resp, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	body, _ := io.ReadAll(resp.Body)
	if len(bytes.TrimSpace(body)) > 0 {
		_ = json.Unmarshal(body, &out)
	}
	return resp.StatusCode, out
}

// doJSON 发任意带 JSON body 的请求；返回状态码 + 解析后的 map。
func doJSON(t *testing.T, ts *httptest.Server, method, path string, body interface{}) (int, map[string]interface{}) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	raw, _ := io.ReadAll(resp.Body)
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp.StatusCode, out
}

func TestHealth(t *testing.T) {
	ts := newTestServer(t)
	code, body := getJSON(t, ts, "/health")
	if code != 200 || body["status"] != "ok" {
		t.Fatalf("/health 期望 200 ok，得到 %d %v", code, body)
	}
}

func TestRolesIncludesCoding(t *testing.T) {
	ts := newTestServer(t)
	code, body := getJSON(t, ts, "/roles")
	if code != 200 {
		t.Fatalf("/roles 状态码 %d", code)
	}
	roles, _ := body["roles"].([]interface{})
	found := false
	for _, r := range roles {
		if m, ok := r.(map[string]interface{}); ok && m["name"] == "coding" {
			found = true
		}
	}
	if !found {
		t.Fatalf("/roles 未含内嵌 coding 角色：%v", body)
	}
}

// TestEmbeddedFrontendServed 验证内嵌 frontend/dist 真的能 serve：
// index.html 出得来、引用的 assets/*.js 出得来、未知路径走 SPA 回退到 index.html。
func TestEmbeddedFrontendServed(t *testing.T) {
	ts := newTestServer(t)

	// GET / → index.html
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	indexBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET / 状态码 %d", resp.StatusCode)
	}
	if !bytes.Contains(bytes.ToLower(indexBody), []byte("<!doctype html")) &&
		!bytes.Contains(bytes.ToLower(indexBody), []byte("<html")) {
		t.Fatalf("GET / 不像 index.html：%.120q", indexBody)
	}

	// 从 index.html 抽一个 assets/*.js 引用并请求它
	m := regexp.MustCompile(`assets/[A-Za-z0-9._-]+\.js`).Find(indexBody)
	if m == nil {
		t.Fatalf("index.html 未引用 assets/*.js：%.200q", indexBody)
	}
	jsResp, err := http.Get(ts.URL + "/" + string(m))
	if err != nil {
		t.Fatalf("GET /%s: %v", m, err)
	}
	defer jsResp.Body.Close()
	if jsResp.StatusCode != 200 {
		t.Fatalf("GET /%s 状态码 %d（内嵌资源未 serve）", m, jsResp.StatusCode)
	}

	// 未知路径 → SPA 回退 index.html（200，非 404）
	spaResp, err := http.Get(ts.URL + "/some/spa/route")
	if err != nil {
		t.Fatalf("GET spa route: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	spaResp.Body.Close()
	if spaResp.StatusCode != 200 {
		t.Fatalf("SPA 回退期望 200，得到 %d", spaResp.StatusCode)
	}
	if !bytes.Equal(bytes.TrimSpace(spaBody), bytes.TrimSpace(indexBody)) {
		t.Fatalf("SPA 回退应返回 index.html 内容")
	}
}

func TestSessionLifecycle(t *testing.T) {
	ts := newTestServer(t)

	// 新建会话
	code, body := doJSON(t, ts, "POST", "/chat/session", map[string]string{"role": "coding"})
	if code != 200 {
		t.Fatalf("POST /chat/session 状态码 %d: %v", code, body)
	}
	sid, _ := body["session_id"].(string)
	if sid == "" || len(sid) != 12 {
		t.Fatalf("session_id 期望 12 位 hex，得到 %q", sid)
	}

	// 坏角色 → 400
	if code, _ := doJSON(t, ts, "POST", "/chat/session", map[string]string{"role": "nope"}); code != 400 {
		t.Fatalf("坏角色期望 400，得到 %d", code)
	}

	// 列会话含刚建的
	_, list := getJSON(t, ts, "/chat/sessions")
	sessions, _ := list["sessions"].([]interface{})
	found := false
	for _, s := range sessions {
		if m, ok := s.(map[string]interface{}); ok && m["id"] == sid {
			found = true
		}
	}
	if !found {
		t.Fatalf("/chat/sessions 未含 %s", sid)
	}
}

// TestPatchSessionLLM 覆盖 model 设/清 + workspace 校验（对齐 Python model_fields_set 语义）。
func TestPatchSessionLLM(t *testing.T) {
	ts := newTestServer(t)
	_, body := doJSON(t, ts, "POST", "/chat/session", map[string]string{"role": "coding"})
	sid := body["session_id"].(string)
	base := "/chat/session/" + sid + "/llm"

	// 设 model
	code, out := doJSON(t, ts, "PATCH", base, map[string]interface{}{"model": "claude-opus-4-7"})
	if code != 200 {
		t.Fatalf("PATCH model 状态码 %d", code)
	}
	ov, _ := out["overrides"].(map[string]interface{})
	if ov["model"] != "claude-opus-4-7" {
		t.Fatalf("model 覆盖未生效：%v", out)
	}

	// clear=true 清空全部覆盖
	_, out = doJSON(t, ts, "PATCH", base, map[string]interface{}{"clear": true})
	ov, _ = out["overrides"].(map[string]interface{})
	if _, ok := ov["model"]; ok {
		t.Fatalf("clear 后 model 应被清掉：%v", out)
	}

	// workspace 不存在 → 400（对齐 Python is_dir 校验）
	if code, _ := doJSON(t, ts, "PATCH", base, map[string]interface{}{"workspace": "/nonexistent/zzz/qqq"}); code != 400 {
		t.Fatalf("坏 workspace 期望 400，得到 %d", code)
	}

	// workspace 合法目录 → 200 且存绝对路径
	dir := t.TempDir()
	code, out = doJSON(t, ts, "PATCH", base, map[string]interface{}{"workspace": dir})
	if code != 200 {
		t.Fatalf("合法 workspace 期望 200，得到 %d: %v", code, out)
	}
	ov, _ = out["overrides"].(map[string]interface{})
	if ws, _ := ov["workspace"].(string); ws == "" {
		t.Fatalf("workspace 覆盖未存：%v", out)
	}

	// 未知会话 → 404
	if code, _ := doJSON(t, ts, "PATCH", "/chat/session/deadbeef/llm", map[string]interface{}{"model": "x"}); code != 404 {
		t.Fatalf("未知会话期望 404，得到 %d", code)
	}
}

// TestTasksCRUD 覆盖任务 HTTP 薄封装（走共享 store）。
func TestTasksCRUD(t *testing.T) {
	ts := newTestServer(t)

	// 空 subject → 400
	if code, _ := doJSON(t, ts, "POST", "/tasks", map[string]string{"subject": "  "}); code != 400 {
		t.Fatalf("空 subject 期望 400，得到 %d", code)
	}

	// 新建
	code, created := doJSON(t, ts, "POST", "/tasks", map[string]string{"subject": "迁移收尾", "description": "P5"})
	if code != 200 {
		t.Fatalf("POST /tasks 状态码 %d: %v", code, created)
	}
	idF, ok := created["id"].(float64)
	if !ok {
		t.Fatalf("新建任务无 id：%v", created)
	}
	id := int64(idF)

	// 列出含刚建的
	_, list := getJSON(t, ts, "/tasks")
	tasks, _ := list["tasks"].([]interface{})
	if len(tasks) == 0 {
		t.Fatalf("/tasks 为空")
	}

	// PATCH 状态 completed
	idPath := "/tasks/" + strconv.FormatInt(id, 10)
	if code, _ := doJSON(t, ts, "PATCH", idPath, map[string]interface{}{"status": "completed"}); code != 200 {
		t.Fatalf("PATCH status 状态码 %d", code)
	}

	// DELETE
	if code, out := doJSON(t, ts, "DELETE", idPath, nil); code != 200 || out["deleted"] != true {
		t.Fatalf("DELETE 期望 200 deleted，得到 %d %v", code, out)
	}

	// 坏 id → 400
	if code, _ := doJSON(t, ts, "PATCH", "/tasks/notanint", map[string]interface{}{"status": "x"}); code != 400 {
		t.Fatalf("坏任务 id 期望 400，得到 %d", code)
	}
}

func TestRoleTemplates(t *testing.T) {
	ts := newTestServer(t)
	code, body := getJSON(t, ts, "/roles/coding/templates")
	if code != 200 {
		t.Fatalf("/roles/coding/templates 状态码 %d", code)
	}
	if _, ok := body["templates"]; !ok {
		t.Fatalf("响应缺 templates 键：%v", body)
	}
}

// TestEventsSSE 验证 SSE：未知会话 404；合法会话连上即收到 hello 事件。
func TestEventsSSE(t *testing.T) {
	ts := newTestServer(t)

	// 未知会话 → 404
	resp, err := http.Get(ts.URL + "/events?session=nope")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("未知会话 SSE 期望 404，得到 %d", resp.StatusCode)
	}

	// 合法会话：连上读到 hello
	_, body := doJSON(t, ts, "POST", "/chat/session", map[string]string{"role": "coding"})
	sid := body["session_id"].(string)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/events?session="+sid, nil)
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("连接 SSE: %v", err)
	}
	defer sseResp.Body.Close()

	sawHello := false
	scanner := bufio.NewScanner(sseResp.Body)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "event: hello") {
			sawHello = true
			break
		}
	}
	cancel()
	if !sawHello {
		t.Fatalf("SSE 未收到 hello 事件")
	}
}

// TestRenderSysPromptForWorkspace 验证 workspace 重渲染器把给定 workdir 渲进 prompt，
// 且与默认 SysPrompt 不同——这是 MainAgent.effectiveSystemPrompt 在桌面壳侧的依赖。
func TestRenderSysPromptForWorkspace(t *testing.T) {
	rt := newTestRuntime(t)
	if rt.RenderSysPromptFor == nil {
		t.Fatal("RenderSysPromptFor 未注入")
	}
	const ws = "E:/some/custom/workspace"
	got := rt.RenderSysPromptFor(ws)
	if !strings.Contains(got, ws) {
		t.Fatalf("重渲染 prompt 未含 workspace 路径 %q", ws)
	}
	if got == rt.SysPrompt {
		t.Fatal("workspace 重渲染应与默认 SysPrompt 不同")
	}
}
