package server

import (
	"crypto/rand"
	"encoding/hex"
	"sync"

	"atlas/internal/agent"
)

// sseEvent 是投递到前端的一条 SSE 事件（event 名 + data 负载）。
type sseEvent struct {
	Event string
	Data  map[string]interface{}
}

// ChatSession 是单次会话的状态容器（对标 Python atlas/api/session.py::ChatSession）。
// 进程内驻留，进程退出即丢（MVP，与 Python 一致）。
type ChatSession struct {
	ID       string
	RoleName string
	History  []map[string]interface{}
	// Overrides 是 per-会话 LLM 覆盖（model/workspace）；与 MainAgent.SessionOverrides
	// 共享同一 map 引用，PATCH /chat/session/{id}/llm 直接 mutate 即下一轮生效。
	Overrides map[string]interface{}
	// Events 是后端→前端的 SSE 推送队列（buffered；emit 非阻塞发送，详见 chat.go）。
	Events chan sseEvent

	busy  sync.Mutex // /chat 期间持有，挡同会话并发提交（TryLock 失败→409）
	mu    sync.Mutex // 保护 agent 懒构造
	agent *agent.MainAgent
}

// ensureAgent 懒构造该会话的 MainAgent（首次 /chat 时）。
func (s *ChatSession) ensureAgent(rt *Runtime) *agent.MainAgent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agent == nil {
		s.agent = rt.NewSessionAgent(s.Overrides)
	}
	return s.agent
}

// SessionRegistry 是全局会话注册表（进程内单例，对标 Python SessionRegistry）。
type SessionRegistry struct {
	mu       sync.Mutex
	sessions map[string]*ChatSession
}

// NewSessionRegistry 构造空注册表。
func NewSessionRegistry() *SessionRegistry {
	return &SessionRegistry{sessions: map[string]*ChatSession{}}
}

// Create 新建会话。Events 用 2048 容量的 buffered channel：SSE 实时消费下足够吸收突发；
// 未连 /events 时 emit 非阻塞丢弃（chat.go），不阻塞 agent。
func (r *SessionRegistry) Create(roleName string) *ChatSession {
	if roleName == "" {
		roleName = "coding"
	}
	sess := &ChatSession{
		ID:        newSessionID(),
		RoleName:  roleName,
		Overrides: map[string]interface{}{},
		Events:    make(chan sseEvent, 2048),
	}
	r.mu.Lock()
	r.sessions[sess.ID] = sess
	r.mu.Unlock()
	return sess
}

// Get 按 id 取会话；不存在返回 nil。
func (r *SessionRegistry) Get(id string) *ChatSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[id]
}

// List 返回所有会话（无序）。
func (r *SessionRegistry) List() []*ChatSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*ChatSession, 0, len(r.sessions))
	for _, s := range r.sessions {
		out = append(out, s)
	}
	return out
}

// emit 非阻塞投递一条事件到 Events（满则丢弃，避免阻塞 agent；正常流程 /events 实时消费，
// channel 不会堆积）。签名与 MainAgent.EventEmitter 一致，可直接赋值给它。
func (s *ChatSession) emit(event string, data map[string]interface{}) {
	select {
	case s.Events <- sseEvent{Event: event, Data: data}:
	default:
	}
}

// newSessionID 生成 12 位 hex 会话 id（对齐 Python uuid4().hex[:12] 的长度与字符集）。
func newSessionID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
