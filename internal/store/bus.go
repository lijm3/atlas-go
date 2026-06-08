package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Send 写入一条消息（对标 Python MessageBus.send）。msgType 空时默认 "message"。
func (s *Store) Send(sender, to, content, msgType string, extra map[string]interface{}) (string, error) {
	if msgType == "" {
		msgType = "message"
	}
	if extra == nil {
		extra = map[string]interface{}{}
	}
	extraJSON, err := json.Marshal(extra)
	if err != nil {
		return "", err
	}
	ts := float64(time.Now().UnixNano()) / 1e9 // 对齐 Python time.time() 的 float 秒
	if _, err := s.db.Exec(
		"INSERT INTO messages (recipient, sender, msg_type, content, extra, ts) VALUES (?, ?, ?, ?, ?, ?)",
		to, sender, msgType, content, string(extraJSON), ts); err != nil {
		return "", err
	}
	return fmt.Sprintf("Sent %s to %s", msgType, to), nil
}

// ReadInbox 原子取走并删除 name 的所有消息（对标 Python read_inbox 的 SELECT+DELETE 单事务）。
// 返回每条 {type, from, content, timestamp, ...extra}，extra 铺平但核心字段优先（不被覆盖）。
func (s *Store) ReadInbox(name string) ([]map[string]interface{}, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(
		"SELECT id, sender, msg_type, content, extra, ts FROM messages WHERE recipient=? ORDER BY id", name)
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	type rec struct {
		id                              int64
		sender, msgType, content, extra string
		ts                              float64
	}
	var recs []rec
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.id, &r.sender, &r.msgType, &r.content, &r.extra, &r.ts); err != nil {
			rows.Close()
			tx.Rollback()
			return nil, err
		}
		recs = append(recs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		tx.Rollback()
		return nil, err
	}
	if len(recs) == 0 {
		tx.Rollback() // 无消息：与 Python "if not rows: return []" 一致
		return []map[string]interface{}{}, nil
	}

	// 单连接下 rows 已关，可在同一 tx 内删除已取走的消息
	placeholders := make([]string, len(recs))
	args := make([]interface{}, len(recs))
	for i, r := range recs {
		placeholders[i] = "?"
		args[i] = r.id
	}
	if _, err := tx.Exec("DELETE FROM messages WHERE id IN ("+strings.Join(placeholders, ",")+")", args...); err != nil {
		tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	out := make([]map[string]interface{}, 0, len(recs))
	for _, r := range recs {
		msg := map[string]interface{}{
			"type":      r.msgType,
			"from":      r.sender,
			"content":   r.content,
			"timestamp": r.ts,
		}
		var extra map[string]interface{}
		if r.extra != "" {
			_ = json.Unmarshal([]byte(r.extra), &extra)
		}
		for k, v := range extra {
			switch k {
			case "type", "from", "content", "timestamp": // 核心字段优先，不被 extra 覆盖
			default:
				msg[k] = v
			}
		}
		out = append(out, msg)
	}
	return out, nil
}

// Broadcast 向 names 中除 sender 外的每个收件人发 broadcast（对标 Python broadcast）。
func (s *Store) Broadcast(sender, content string, names []string) (string, error) {
	count := 0
	for _, n := range names {
		if n != sender {
			if _, err := s.Send(sender, n, content, "broadcast", nil); err != nil {
				return "", err
			}
			count++
		}
	}
	return fmt.Sprintf("Broadcast to %d teammates", count), nil
}
