package managers

import (
	"path/filepath"
	"testing"
	"time"

	"atlas/internal/config"
	"atlas/internal/llm"
	"atlas/internal/store"
)

// teammateMockClient 满足 compress.Summarizer，避免单测打真实 LLM。
type teammateMockClient struct {
	fn func() (*llm.Message, error)
}

func (m *teammateMockClient) CallAPI(messages []map[string]interface{}, opts *llm.CallOptions) (*llm.Message, error) {
	return m.fn()
}

func newTeammateTestMgr(t *testing.T, client *teammateMockClient) (*TeammateManager, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	cfg := config.Load()
	cfg.WorkDir = dir
	cfg.TeamDir = filepath.Join(dir, ".team")
	cfg.TranscriptDir = filepath.Join(dir, ".transcripts")
	cfg.IdleTimeout = 2      // 快速空闲超时
	cfg.PollInterval = 1     // 1s 轮询
	cfg.TokenThreshold = 1e9 // 禁用压缩，避免干扰
	return NewTeammateManager(st, client, cfg), st
}

func TestTeammateListEmpty(t *testing.T) {
	tm, _ := newTeammateTestMgr(t, &teammateMockClient{})
	if got := tm.List(); got != "No teammates." {
		t.Errorf("空团队应返回 No teammates.，得到 %q", got)
	}
	if len(tm.MemberNames()) != 0 {
		t.Error("空团队 MemberNames 应为空")
	}
}

// 自动认领：队友每轮立即 idle → 进空闲阶段轮询 FindClaimable + TryClaim → 认领任务。
func TestTeammateAutoClaim(t *testing.T) {
	mock := &teammateMockClient{fn: func() (*llm.Message, error) {
		return &llm.Message{
			Content:    []llm.ContentBlock{{Type: "tool_use", ID: "i", Name: "idle", Input: map[string]interface{}{}}},
			StopReason: "tool_use",
		}, nil
	}}
	tm, st := newTeammateTestMgr(t, mock)
	st.Create("待认领任务", "") // id=1，pending、无 owner、无依赖 → 可认领

	if msg := tm.Spawn("alice", "dev", "start"); msg == "" {
		t.Fatal("Spawn 应返回提示")
	}
	defer tm.ShutdownAll()

	// 等待空闲阶段自动认领（IdleTimeout=2, PollInterval=1）
	claimed := false
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && !claimed {
		dtos, _ := st.ListDicts()
		for _, d := range dtos {
			if d.ID == 1 && d.Owner != nil && *d.Owner == "alice" {
				claimed = true
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !claimed {
		t.Error("队友 alice 应在空闲阶段自动认领任务 #1")
	}
}
