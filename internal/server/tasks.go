package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"atlas/internal/store"
)

// handleListTasks（GET /tasks）：走共享 store，返回 {tasks:[...]}（字段对齐前端 TaskInfo）。
func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	dtos, err := s.rt.Store.ListDicts()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"detail": err.Error()})
		return
	}
	if dtos == nil {
		dtos = []store.Task{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"tasks": dtos})
}

// handleCreateTask（POST /tasks, body {subject, description?}）。
func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Subject     string `json:"subject"`
		Description string `json:"description"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.Subject) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": "subject 不能为空"})
		return
	}
	js, err := s.rt.Store.Create(body.Subject, body.Description)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"detail": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, js)
}

// handlePatchTask（PATCH /tasks/{tid}, body {status?,owner?,addBlockedBy?,removeBlockedBy?}）。
// owner 走 claim（顺带置 in_progress）；status/blockedBy 走 update（对标 Python tasks.py）。
func (s *Server) handlePatchTask(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": "无效任务 id"})
		return
	}
	var body struct {
		Status          *string `json:"status"`
		Owner           *string `json:"owner"`
		AddBlockedBy    []int64 `json:"addBlockedBy"`
		RemoveBlockedBy []int64 `json:"removeBlockedBy"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	if body.Owner != nil {
		res, cerr := s.rt.Store.Claim(tid, *body.Owner)
		if cerr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"detail": cerr.Error()})
			return
		}
		if strings.HasPrefix(res, "Error") {
			writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": res})
			return
		}
	}

	if body.Status != nil || body.AddBlockedBy != nil || body.RemoveBlockedBy != nil {
		status := ""
		if body.Status != nil {
			status = *body.Status
		}
		res, uerr := s.rt.Store.Update(tid, status, body.AddBlockedBy, body.RemoveBlockedBy)
		if uerr != nil {
			writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": uerr.Error()})
			return
		}
		if strings.HasPrefix(res, "Task ") && strings.Contains(res, "deleted") {
			writeJSON(w, http.StatusOK, map[string]interface{}{"id": tid, "deleted": true})
			return
		}
		writeRawJSON(w, http.StatusOK, res)
		return
	}

	// 只 PATCH 了 owner：返回最新状态
	js, gerr := s.rt.Store.Get(tid)
	if gerr != nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": gerr.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, js)
}

// handleDeleteTask（DELETE /tasks/{tid}）：软删（status=deleted）。
func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"detail": "无效任务 id"})
		return
	}
	if _, uerr := s.rt.Store.Update(tid, "deleted", nil, nil); uerr != nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"detail": uerr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"id": tid, "deleted": true})
}
