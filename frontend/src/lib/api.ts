// 后端 API 客户端 — 同源访问,base 由 PyWebView 注入 window.__ATLAS__.base,
// dev 模式下 Vite proxy 会把 /chat /events 等转到 127.0.0.1:8765(见 vite.config.ts)。
const BASE = (typeof window !== "undefined" && window.__ATLAS__?.base) || "";

export type RoleInfo = {
  name: string;
  display_name: string;
  description: string;
  version: string;
};

export type SessionInfo = {
  id: string;
  role: string;
  messages: number;
};

export async function listRoles(): Promise<RoleInfo[]> {
  const resp = await fetch(`${BASE}/roles`);
  if (!resp.ok) throw new Error(`/roles ${resp.status}`);
  const data = await resp.json();
  return data.roles;
}

export async function createSession(role: string): Promise<{ session_id: string; role: string }> {
  const resp = await fetch(`${BASE}/chat/session`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ role }),
  });
  if (!resp.ok) throw new Error(`/chat/session ${resp.status}`);
  return resp.json();
}

export async function sendChat(sessionId: string, text: string): Promise<void> {
  const resp = await fetch(`${BASE}/chat?session=${encodeURIComponent(sessionId)}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ text }),
  });
  if (!resp.ok) {
    const t = await resp.text();
    throw new Error(`/chat ${resp.status}: ${t}`);
  }
}

// === 任务管理 ===

export type TaskInfo = {
  id: number;
  subject: string;
  description: string;
  status: string; // pending / in_progress / completed
  owner: string | null;
  blockedBy: number[];
};

export async function listTasks(): Promise<TaskInfo[]> {
  const resp = await fetch(`${BASE}/tasks`);
  if (!resp.ok) throw new Error(`/tasks ${resp.status}`);
  const data = await resp.json();
  return data.tasks || [];
}

export async function createTask(subject: string, description = ""): Promise<TaskInfo> {
  const resp = await fetch(`${BASE}/tasks`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ subject, description }),
  });
  if (!resp.ok) throw new Error(`/tasks ${resp.status}: ${await resp.text()}`);
  return resp.json();
}

export async function patchTask(
  id: number,
  patch: { status?: string; owner?: string; addBlockedBy?: number[]; removeBlockedBy?: number[] },
): Promise<TaskInfo | { id: number; deleted: true }> {
  const resp = await fetch(`${BASE}/tasks/${id}`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!resp.ok) throw new Error(`PATCH /tasks/${id} ${resp.status}`);
  return resp.json();
}

export async function deleteTask(id: number): Promise<void> {
  const resp = await fetch(`${BASE}/tasks/${id}`, { method: "DELETE" });
  if (!resp.ok) throw new Error(`DELETE /tasks/${id} ${resp.status}`);
}

// === 模板 ===

export type RoleTemplate = {
  title: string;
  icon: string;
  description: string;
  prompt: string;
};

export async function listRoleTemplates(roleName: string): Promise<RoleTemplate[]> {
  const resp = await fetch(`${BASE}/roles/${encodeURIComponent(roleName)}/templates`);
  if (!resp.ok) throw new Error(`/roles/${roleName}/templates ${resp.status}`);
  const data = await resp.json();
  return data.templates || [];
}

// === per-会话覆盖(§8.6.5) ===

export async function patchSessionLLM(
  sessionId: string,
  patch: { model?: string | null; workspace?: string | null; clear?: boolean },
): Promise<{ session_id: string; overrides: Record<string, any> }> {
  const resp = await fetch(
    `${BASE}/chat/session/${encodeURIComponent(sessionId)}/llm`,
    {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(patch),
    },
  );
  if (!resp.ok) {
    const t = await resp.text();
    throw new Error(`PATCH /chat/session/${sessionId}/llm ${resp.status}: ${t}`);
  }
  return resp.json();
}

// SSE 订阅 — 调用方传 onEvent 处理具体事件。
// 返回 EventSource 实例,调用方可调 close() 主动断开。
export function subscribeEvents(
  sessionId: string,
  handlers: Record<string, (data: any) => void>,
): EventSource {
  const url = `${BASE}/events?session=${encodeURIComponent(sessionId)}`;
  const es = new EventSource(url);
  for (const [event, fn] of Object.entries(handlers)) {
    es.addEventListener(event, (ev: MessageEvent) => {
      try {
        const data = ev.data ? JSON.parse(ev.data) : {};
        fn(data);
      } catch {
        fn(ev.data);
      }
    });
  }
  return es;
}
