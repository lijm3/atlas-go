package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// handleChat（POST /chat?session=）：阻塞跑 MainAgent.AgentLoop，工具/流式事件经 SSE 推前端。
// 同会话并发提交直接 409（busy.TryLock），防两次提交互相覆盖 EventEmitter。
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("session")
	if sid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": "missing ?session=<id>"})
		return
	}
	sess := s.reg.Get(sid)
	if sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": "session not found: " + sid})
		return
	}
	if !sess.busy.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]interface{}{"detail": "session is busy"})
		return
	}
	defer sess.busy.Unlock()

	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": err.Error()})
		return
	}

	ag := sess.ensureAgent(s.rt)
	ag.EventEmitter = sess.emit // 直接复用：签名一致，agent 内 emit 全部投到 SSE channel
	defer func() { ag.EventEmitter = nil }()

	// user 输入入 history（content block 形式，与 REPL 一致）
	sess.History = append(sess.History, map[string]interface{}{
		"role":    "user",
		"content": []interface{}{map[string]interface{}{"type": "text", "text": body.Text}},
	})
	sess.emit("user_message", map[string]interface{}{"text": body.Text})

	// 同步跑 agent；panic 兜底 → agent_error（agent_done 由 AgentLoop 自身的 defer 发）
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				sess.emit("agent_error", map[string]interface{}{"error": fmt.Sprintf("%v", rec)})
			}
		}()
		sess.History = ag.AgentLoop(sess.History)
	}()

	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "session_id": sid})
}

// handleEvents（GET /events?session=）：单向 SSE，把 session.Events 推给前端。
// 客户端断开由 r.Context().Done() 检测；15s 无事件发 ": ping" 心跳防中间层掐连接。
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("session")
	sess := s.reg.Get(sid)
	if sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": "session not found: " + sid})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")

	writeSSE(w, "hello", map[string]interface{}{"session": sid})
	flusher.Flush()

	ctx := r.Context()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sess.Events:
			writeSSE(w, ev.Event, ev.Data)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// writeSSE 写一条 SSE 事件（data 用不转义 HTML 的 JSON，保留中文原文，对齐 Python ensure_ascii=False）。
func writeSSE(w http.ResponseWriter, event string, data map[string]interface{}) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(data)
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, bytes.TrimRight(buf.Bytes(), "\n"))
}
