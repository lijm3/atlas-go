package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Task 是任务的结构化表示。字段顺序即 JSON 序列化顺序，与 Python _row_to_dict
// 的插入顺序一致：id/subject/description/status/owner/blockedBy。
type Task struct {
	ID          int64   `json:"id"`
	Subject     string  `json:"subject"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	Owner       *string `json:"owner"`     // NULL → null（Python owner=None）
	BlockedBy   []int64 `json:"blockedBy"` // 驼峰；空时为 []（非 null）
}

// scanTask 把一行扫成 Task（owner NULL→nil，blocked_by JSON→[]int64）。
func scanTask(row scanner) (Task, error) {
	var (
		id                                          int64
		subject, description, status, blockedByJSON string
		owner                                       sql.NullString
	)
	if err := row.Scan(&id, &subject, &description, &status, &owner, &blockedByJSON); err != nil {
		return Task{}, err
	}
	var ownerPtr *string
	if owner.Valid {
		ownerPtr = &owner.String
	}
	return Task{id, subject, description, status, ownerPtr, parseBlockedBy(blockedByJSON)}, nil
}

// parseBlockedBy 解析 blocked_by 列（JSON 数组文本）→ []int64，空/异常返回空 slice。
func parseBlockedBy(s string) []int64 {
	bl := []int64{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &bl)
		if bl == nil {
			bl = []int64{}
		}
	}
	return bl
}

// marshalBlockedBy 把 id 列表序列化回数据库存储格式（紧凑 JSON 数组，Python 端用
// json.loads 解析，故 [2,3] 与 [2, 3] 互通）。
func marshalBlockedBy(bl []int64) string {
	if len(bl) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(bl)
	return string(b)
}

// taskJSON 复刻 Python json.dumps(dict, indent=2) 的输出（缩进 2、键序固定、不转义 HTML）。
// 有意偏离：Python 默认 ensure_ascii=True 会把中文转 \uXXXX，这里保留中文原文
// （对 LLM 更可读、不影响语义；纯 ASCII 时与 Python 字节一致）。
func taskJSON(t Task) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(t)
	return strings.TrimRight(buf.String(), "\n")
}

// loadTask 按 id 读单行。找不到返回 (zero, false, nil)。
func (s *Store) loadTask(tid int64) (Task, bool, error) {
	t, err := scanTask(s.db.QueryRow(
		"SELECT id, subject, description, status, owner, blocked_by FROM tasks WHERE id=?", tid))
	if err == sql.ErrNoRows {
		return Task{}, false, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	return t, true, nil
}

// Create 新建任务，返回新任务的 indent JSON（对标 Python create）。
func (s *Store) Create(subject, description string) (string, error) {
	res, err := s.db.Exec(
		"INSERT INTO tasks (subject, description, status, owner, blocked_by) VALUES (?, ?, 'pending', NULL, '[]')",
		subject, description)
	if err != nil {
		return "", err
	}
	tid, err := res.LastInsertId()
	if err != nil {
		return "", err
	}
	t, _, err := s.loadTask(tid)
	if err != nil {
		return "", err
	}
	return taskJSON(t), nil
}

// Get 返回任务详情 JSON；不存在返回 error（对标 Python _load 抛 ValueError）。
func (s *Store) Get(tid int64) (string, error) {
	t, ok, err := s.loadTask(tid)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("Task %d not found", tid)
	}
	return taskJSON(t), nil
}

// Update 更新任务状态/依赖（对标 Python update）。
// status="deleted" 删行并返回提示；status="completed" 解锁所有下游。
// 空 status 表示不改状态；add/removeBlockedBy 为空表示不改依赖。
func (s *Store) Update(tid int64, status string, addBlockedBy, removeBlockedBy []int64) (string, error) {
	t, ok, err := s.loadTask(tid)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("Task %d not found", tid)
	}

	if status != "" {
		if status == "deleted" {
			if _, err := s.db.Exec("DELETE FROM tasks WHERE id=?", tid); err != nil {
				return "", err
			}
			return fmt.Sprintf("Task %d deleted", tid), nil
		}
		if _, err := s.db.Exec("UPDATE tasks SET status=? WHERE id=?", status, tid); err != nil {
			return "", err
		}
		if status == "completed" {
			if err := s.unblockDownstream(tid); err != nil {
				return "", err
			}
		}
	}

	if len(addBlockedBy) > 0 {
		set := map[int64]bool{}
		for _, x := range t.BlockedBy {
			set[x] = true
		}
		for _, x := range addBlockedBy {
			set[x] = true
		}
		merged := make([]int64, 0, len(set))
		for x := range set {
			merged = append(merged, x)
		}
		sort.Slice(merged, func(i, j int) bool { return merged[i] < merged[j] }) // 对齐 Python sorted()
		if _, err := s.db.Exec("UPDATE tasks SET blocked_by=? WHERE id=?", marshalBlockedBy(merged), tid); err != nil {
			return "", err
		}
	}

	if len(removeBlockedBy) > 0 {
		rm := map[int64]bool{}
		for _, x := range removeBlockedBy {
			rm[x] = true
		}
		kept := make([]int64, 0, len(t.BlockedBy))
		for _, x := range t.BlockedBy {
			if !rm[x] {
				kept = append(kept, x) // 保持原顺序（对齐 Python 列表推导）
			}
		}
		if _, err := s.db.Exec("UPDATE tasks SET blocked_by=? WHERE id=?", marshalBlockedBy(kept), tid); err != nil {
			return "", err
		}
	}

	t2, _, err := s.loadTask(tid)
	if err != nil {
		return "", err
	}
	return taskJSON(t2), nil
}

// unblockDownstream 移除所有任务对 tid 的依赖（对标 Python completed 分支：
// LIKE 粗筛 + JSON 精确过滤）。单连接下先收集再更新，避免 rows 未关时 Exec 死锁。
func (s *Store) unblockDownstream(tid int64) error {
	like := "%" + strconv.FormatInt(tid, 10) + "%"
	rows, err := s.db.Query("SELECT id, blocked_by FROM tasks WHERE blocked_by LIKE ?", like)
	if err != nil {
		return err
	}
	type pair struct {
		id int64
		bl []int64
	}
	var updates []pair
	for rows.Next() {
		var rid int64
		var blJSON string
		if err := rows.Scan(&rid, &blJSON); err != nil {
			rows.Close()
			return err
		}
		bl := parseBlockedBy(blJSON)
		found := false
		kept := make([]int64, 0, len(bl))
		for _, x := range bl {
			if x == tid { // 精确判断，规避 LIKE 误命中（如 tid=2 命中 "12"）
				found = true
			} else {
				kept = append(kept, x)
			}
		}
		if found {
			updates = append(updates, pair{rid, kept})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range updates {
		if _, err := s.db.Exec("UPDATE tasks SET blocked_by=? WHERE id=?", marshalBlockedBy(u.bl), u.id); err != nil {
			return err
		}
	}
	return nil
}

// ListDicts 列出所有任务（结构化，给 HTTP/UI 或队友用，按 id 升序）。
func (s *Store) ListDicts() ([]Task, error) {
	rows, err := s.db.Query("SELECT id, subject, description, status, owner, blocked_by FROM tasks ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListAll 列出所有任务（给 LLM 的渲染版本，对标 Python list_all）。
func (s *Store) ListAll() (string, error) {
	dtos, err := s.ListDicts()
	if err != nil {
		return "", err
	}
	if len(dtos) == 0 {
		return "No tasks.", nil
	}
	symbols := map[string]string{"pending": "[ ]", "in_progress": "[>]", "completed": "[x]"}
	lines := make([]string, 0, len(dtos))
	for _, t := range dtos {
		sym, ok := symbols[t.Status]
		if !ok {
			sym = "[?]"
		}
		owner := ""
		if t.Owner != nil && *t.Owner != "" {
			owner = " @" + *t.Owner
		}
		blocked := ""
		if len(t.BlockedBy) > 0 {
			blocked = " (blocked by: " + renderIntList(t.BlockedBy) + ")"
		}
		lines = append(lines, fmt.Sprintf("%s #%d: %s%s%s", sym, t.ID, t.Subject, owner, blocked))
	}
	return strings.Join(lines, "\n"), nil
}

// renderIntList 复刻 Python list repr：[2, 3]（逗号+空格）。
func renderIntList(xs []int64) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = strconv.FormatInt(x, 10)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// Claim 非抢占式认领（直接覆盖 owner，对标 Python claim）。
func (s *Store) Claim(tid int64, owner string) (string, error) {
	res, err := s.db.Exec("UPDATE tasks SET owner=?, status='in_progress' WHERE id=?", owner, tid)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Sprintf("Error: Task %d not found", tid), nil
	}
	return fmt.Sprintf("Claimed task #%d for %s", tid, owner), nil
}

// FindClaimable 查找可自动认领的任务：pending && owner IS NULL && blocked_by=='[]'。
func (s *Store) FindClaimable() ([]Task, error) {
	rows, err := s.db.Query(
		"SELECT id, subject, description, status, owner, blocked_by FROM tasks " +
			"WHERE status='pending' AND owner IS NULL AND blocked_by='[]' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TryClaim 原子认领：仅当任务仍是 pending && owner 为空时成功（对标 Python try_claim）。
func (s *Store) TryClaim(tid int64, owner string) (bool, error) {
	res, err := s.db.Exec(
		"UPDATE tasks SET owner=?, status='in_progress' WHERE id=? AND owner IS NULL AND status='pending'",
		owner, tid)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}
