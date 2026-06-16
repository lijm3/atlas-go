package server

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	rootassets "atlas"
)

// Server 持有共享 Runtime + 会话注册表 + 内嵌前端 dist，装配为一个 http.Handler。
type Server struct {
	rt   *Runtime
	reg  *SessionRegistry
	dist fs.FS
}

// New 构造 Server（取内嵌 frontend/dist 子树作静态根）。
func New(rt *Runtime) (*Server, error) {
	dist, err := fs.Sub(rootassets.FrontendFS, "frontend/dist")
	if err != nil {
		return nil, err
	}
	return &Server{rt: rt, reg: NewSessionRegistry(), dist: dist}, nil
}

// Handler 装配全部路由（Go 1.22 method+path 模式；精确路由优先于 catch-all "GET /"）。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// 系统
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"status": "ok", "version": "0.1.0"})
	})
	mux.HandleFunc("GET /roles", s.handleRoles)

	// 会话
	mux.HandleFunc("POST /chat/session", s.handleCreateSession)
	mux.HandleFunc("GET /chat/sessions", s.handleListSessions)
	mux.HandleFunc("PATCH /chat/session/{sid}/llm", s.handlePatchSessionLLM)

	// 对话
	mux.HandleFunc("POST /chat", s.handleChat)
	mux.HandleFunc("GET /events", s.handleEvents)

	// 任务
	mux.HandleFunc("GET /tasks", s.handleListTasks)
	mux.HandleFunc("POST /tasks", s.handleCreateTask)
	mux.HandleFunc("PATCH /tasks/{tid}", s.handlePatchTask)
	mux.HandleFunc("DELETE /tasks/{tid}", s.handleDeleteTask)

	// 模板
	mux.HandleFunc("GET /roles/{name}/templates", s.handleRoleTemplates)

	// 静态前端（内嵌 dist）：/assets/* 直出，其余路径走 SPA fallback（→ index.html）
	mux.Handle("GET /assets/", http.FileServerFS(s.dist))
	mux.HandleFunc("GET /", s.handleSPA)

	return mux
}

// handleRoles 列出角色（GET /roles）。
func (s *Server) handleRoles(w http.ResponseWriter, r *http.Request) {
	type roleDTO struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		Description string `json:"description"`
		Version     string `json:"version"`
	}
	out := []roleDTO{}
	if s.rt.Registry != nil {
		for _, name := range s.rt.Registry.List() {
			if p, err := s.rt.Registry.Get(name); err == nil {
				out = append(out, roleDTO{p.Name, p.DisplayName, p.Description, p.Version})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"roles": out})
}

// handleCreateSession 新建会话（POST /chat/session, body {role}）。
func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role string `json:"role"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Role == "" {
		body.Role = "coding"
	}
	if s.rt.Registry != nil {
		if _, err := s.rt.Registry.Get(body.Role); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": err.Error()})
			return
		}
	}
	sess := s.reg.Create(body.Role)
	writeJSON(w, http.StatusOK, map[string]interface{}{"session_id": sess.ID, "role": sess.RoleName})
}

// handleListSessions（GET /chat/sessions）。
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	type sessDTO struct {
		ID       string `json:"id"`
		Role     string `json:"role"`
		Messages int    `json:"messages"`
	}
	out := []sessDTO{}
	for _, sess := range s.reg.List() {
		out = append(out, sessDTO{sess.ID, sess.RoleName, len(sess.History)})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"sessions": out})
}

// handlePatchSessionLLM per-会话 LLM 覆盖（PATCH /chat/session/{sid}/llm, body {model?,workspace?,clear?}）。
// 用 RawMessage 区分「字段未传」与「显式传 null」（对齐 Python model_fields_set 语义）。
func (s *Server) handlePatchSessionLLM(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	sess := s.reg.Get(sid)
	if sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": "session not found: " + sid})
		return
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": err.Error()})
		return
	}
	if c, ok := raw["clear"]; ok {
		var clear bool
		_ = json.Unmarshal(c, &clear)
		if clear {
			delete(sess.Overrides, "model")
			delete(sess.Overrides, "workspace")
			writeJSON(w, http.StatusOK, map[string]interface{}{"session_id": sid, "overrides": sess.Overrides})
			return
		}
	}
	if m, ok := raw["model"]; ok {
		var model *string
		_ = json.Unmarshal(m, &model)
		if model == nil {
			delete(sess.Overrides, "model")
		} else {
			sess.Overrides["model"] = *model
		}
	}
	if ws, ok := raw["workspace"]; ok {
		var workspace *string
		_ = json.Unmarshal(ws, &workspace)
		if workspace == nil {
			delete(sess.Overrides, "workspace")
		} else {
			// 校验存在且是目录（对齐 Python is_dir → 400），存绝对路径供 system prompt 重渲染。
			// MVP：仅注入 system prompt 的 workdir 行（见 MainAgent.effectiveSystemPrompt），
			// 工具实际执行 cwd 仍走 WORKDIR（与 Python MVP 一致）。
			p := expandUser(*workspace)
			info, statErr := os.Stat(p)
			if statErr != nil || !info.IsDir() {
				writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": "workspace 不存在或不是目录: " + *workspace})
				return
			}
			if abs, aerr := filepath.Abs(p); aerr == nil {
				p = abs
			}
			sess.Overrides["workspace"] = p
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"session_id": sid, "overrides": sess.Overrides})
}

// handleSPA 服务内嵌前端：命中文件直出，否则返回 index.html（SPA fallback）。
func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if _, err := fs.Stat(s.dist, name); err != nil {
		name = "index.html"
	}
	http.ServeFileFS(w, r, s.dist, name)
}

// expandUser 把前导 ~ 展开为用户主目录（对齐 Python Path.expanduser）。无法解析时原样返回。
func expandUser(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// writeJSON 写 JSON 响应（不转义 HTML，保留中文/符号原文，对齐 Python ensure_ascii=False）。
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// writeRawJSON 写一段已是 JSON 文本的响应体（store.Create/Update 直接返回 JSON 字符串）。
func writeRawJSON(w http.ResponseWriter, status int, jsonStr string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(jsonStr))
}
