// Package store 是持久化层（对标 Python managers/task_manager.py + message_bus.py），
// 用纯 Go 的 modernc.org/sqlite 承载 TaskManager 与 MessageBus 的单文件 SQLite 状态。
//
// 与 Python 版字节兼容：表结构、列名、blocked_by 的 JSON 数组文本均一致，
// 故 Go 与运行中的 Python 可共用同一个 .gena.db 交叉读写（方案 §4.5）。
package store

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，driver 名 "sqlite"，CGO_ENABLED=0 可用
)

// scanner 抽象 *sql.Row 与 *sql.Rows 的公共 Scan，便于复用扫描逻辑。
type scanner interface {
	Scan(dest ...any) error
}

// Store 持有 SQLite 连接，承载 tasks 与 messages 两张表。
//
// SetMaxOpenConns(1) 把所有读写串行化到单连接 —— 等价 Python 版「单 sqlite 连接 +
// RLock」的并发模型，规避 SQLite 多写 "database is locked"，对 P4 多 goroutine
// 队友并发场景安全。注意：单连接下，未关闭的 *sql.Rows 会占用唯一连接，其间
// 不能再发 Exec，否则死锁——读写分离的逻辑必须「先读完关闭、再写」。
type Store struct {
	db *sql.DB
}

// Open 打开（或创建）dbPath 处的数据库并初始化 schema。
func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	db.SetMaxOpenConns(1)
	// PRAGMA 对齐 Python：WAL 让读写不互阻、NORMAL 降 fsync 频率、foreign_keys 备用
	//（当前两表无外键约束，设上对齐 Python，不依赖其效果）。
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("设置 %q 失败: %w", pragma, err)
		}
	}
	s := &Store{db: db}
	if err := s.initSchema(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭底层连接。
func (s *Store) Close() error { return s.db.Close() }

// initSchema 建 tasks + messages 表与索引（CREATE IF NOT EXISTS，与 Python 字节一致）。
func (s *Store) initSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS tasks (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            subject     TEXT NOT NULL,
            description TEXT NOT NULL DEFAULT '',
            status      TEXT NOT NULL DEFAULT 'pending',
            owner       TEXT,
            blocked_by  TEXT NOT NULL DEFAULT '[]'
        )`,
		`CREATE TABLE IF NOT EXISTS messages (
            id        INTEGER PRIMARY KEY AUTOINCREMENT,
            recipient TEXT NOT NULL,
            sender    TEXT NOT NULL,
            msg_type  TEXT NOT NULL DEFAULT 'message',
            content   TEXT NOT NULL,
            extra     TEXT NOT NULL DEFAULT '{}',
            ts        REAL NOT NULL
        )`,
		`CREATE INDEX IF NOT EXISTS idx_messages_recipient ON messages(recipient, id)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("建表失败: %w", err)
		}
	}
	return nil
}
