<script lang="ts">
  import { onMount, onDestroy } from "svelte";
  import Sidebar from "./lib/Sidebar.svelte";
  import Welcome from "./lib/Welcome.svelte";
  import Composer from "./lib/Composer.svelte";
  import ChatView from "./lib/ChatView.svelte";
  import { createSession, sendChat, subscribeEvents, listRoles, patchSessionLLM } from "./lib/api";

  // 对话项 — 两种形态:文本气泡 / 工具卡片(call + result 合并展示)
  export type ChatItem =
    | {
        kind: "text";
        role: "user" | "assistant";
        text: string;
        streaming?: boolean;
      }
    | {
        kind: "tool";
        id: string;
        name: string;
        input: any;
        status?: string;
        output?: string;
        durationMs?: number;
        error?: string | null;
        pending: boolean;
      };

  let sessionId: string = "";
  let composerValue: string = "";
  let pending: boolean = false;
  let items: ChatItem[] = [];
  let backendError: string = "";

  // 模型选择(§8.6.5):空 label 显示"默认模型",PATCH /chat/session/<id>/llm 改 sess.overrides
  const DEFAULT_MODEL_LABEL = "默认模型";
  let modelLabel: string = DEFAULT_MODEL_LABEL;
  // 候选模型表 — MVP 硬编码常见的几个,Phase B 改为后端 /llm/models 拉
  const modelOptions: string[] = [DEFAULT_MODEL_LABEL, "gpt-5.4", "gpt-5", "claude-opus-4-7", "claude-sonnet-4-6"];

  async function handleSelectModel(model: string) {
    if (!sessionId) return;
    const isDefault = model === DEFAULT_MODEL_LABEL;
    const prevLabel = modelLabel;
    modelLabel = model; // 乐观更新,失败再回滚
    try {
      await patchSessionLLM(sessionId, isDefault ? { clear: true } : { model });
    } catch (e: any) {
      modelLabel = prevLabel;
      console.warn("[atlas] 切换模型失败,已回滚:", e);
      items = [
        ...items,
        { kind: "text", role: "assistant", text: `[切换模型失败] ${e?.message || e}` },
      ];
    }
  }

  // 工作目录覆盖(§8.6.5):MVP 用 window.prompt 让用户手输路径;Phase B 接 PyWebView file_dialog
  const DEFAULT_WORKSPACE_LABEL = "选择文件夹(可选)";
  let workspaceLabel: string = DEFAULT_WORKSPACE_LABEL;

  async function handleSelectWorkspace() {
    if (!sessionId) return;
    const current = workspaceLabel === DEFAULT_WORKSPACE_LABEL ? "" : workspaceLabel;
    // 留空 = 清掉覆盖,回到默认 WORKDIR
    const input = window.prompt("输入工作目录绝对路径(留空恢复默认):", current);
    if (input === null) return; // 用户取消
    const trimmed = input.trim();
    const prevLabel = workspaceLabel;
    workspaceLabel = trimmed || DEFAULT_WORKSPACE_LABEL;
    try {
      await patchSessionLLM(sessionId, trimmed ? { workspace: trimmed } : { workspace: null });
    } catch (e: any) {
      workspaceLabel = prevLabel;
      console.warn("[atlas] 切换工作目录失败,已回滚:", e);
      items = [
        ...items,
        { kind: "text", role: "assistant", text: `[切换工作目录失败] ${e?.message || e}` },
      ];
    }
  }

  let sidebar: Sidebar; // 拿到 ref 调 sidebar.refresh()
  let es: EventSource | null = null;
  let menuCleanup: (() => void) | null = null;

  // 累加 assistant_token 到末尾的 streaming 消息;没有就新建一条
  function appendAssistantToken(piece: string) {
    const last = items[items.length - 1];
    if (last && last.kind === "text" && last.role === "assistant" && last.streaming) {
      last.text += piece;
      items = items;
    } else {
      items = [
        ...items,
        { kind: "text", role: "assistant", text: piece, streaming: true },
      ];
    }
  }

  // 流式 assistant 消息结束:清掉 streaming 标记,后续 token 不再追加到这条
  function finalizeStreamingAssistant() {
    const last = items[items.length - 1];
    if (last && last.kind === "text" && last.role === "assistant" && last.streaming) {
      last.streaming = false;
      items = items;
    }
  }

  function handleToolCall(data: { id: string; name: string; input: any }) {
    finalizeStreamingAssistant();
    items = [
      ...items,
      {
        kind: "tool",
        id: data.id,
        name: data.name,
        input: data.input,
        pending: true,
      },
    ];
  }

  function handleToolResult(data: {
    id: string;
    name: string;
    status: string;
    output: string;
    duration_ms: number;
    error?: string | null;
  }) {
    // 找最近一条 id 匹配的 tool 卡片,把结果填进去
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i];
      if (it.kind === "tool" && it.id === data.id) {
        it.status = data.status;
        it.output = data.output;
        it.durationMs = data.duration_ms;
        it.error = data.error ?? null;
        it.pending = false;
        items = items;
        return;
      }
    }
    // 兜底:没找到 tool_call(理论上不应该),建一条独立 tool 卡片
    items = [
      ...items,
      {
        kind: "tool",
        id: data.id,
        name: data.name,
        input: {},
        status: data.status,
        output: data.output,
        durationMs: data.duration_ms,
        error: data.error ?? null,
        pending: false,
      },
    ];
  }

  // SSE 事件 handler 集中在这,新建会话切换流时复用同一份(避免重复定义)
  const eventHandlers = {
    user_message: () => {
      /* 后端回放 user 消息,UI 已乐观更新,忽略 */
    },
    assistant_token: (data: { text: string }) => {
      appendAssistantToken(data.text);
    },
    tool_call: handleToolCall,
    tool_result: handleToolResult,
    agent_done: () => {
      finalizeStreamingAssistant();
      pending = false;
    },
    agent_error: (data: { error: string }) => {
      finalizeStreamingAssistant();
      items = [
        ...items,
        {
          kind: "text",
          role: "assistant",
          text: `[运行出错] ${data?.error || "unknown"}`,
        },
      ];
      pending = false;
    },
  };

  onMount(async () => {
    // 顶部 PyWebView 菜单事件(在 desktop.py::_build_menu 中通过 evaluate_js 触发)
    const onAbout = (ev: Event) => {
      const d = (ev as CustomEvent<{ name: string; version: string; url: string }>).detail || {};
      window.alert(`${d.name || "atlas"} ${d.version || ""}\n\n桌面多角色 Agent 平台\n${d.url || ""}`);
    };
    const onRevealWorkdir = (ev: Event) => {
      const d = (ev as CustomEvent<{ path: string }>).detail || { path: "" };
      // MVP 阶段不调系统文件管理器(打包前不引入 webview JS bridge),先弹路径
      window.alert(`工作目录:\n${d.path}`);
    };
    window.addEventListener("atlas:about", onAbout);
    window.addEventListener("atlas:reveal-workdir", onRevealWorkdir);
    menuCleanup = () => {
      window.removeEventListener("atlas:about", onAbout);
      window.removeEventListener("atlas:reveal-workdir", onRevealWorkdir);
    };

    try {
      const roles = await listRoles();
      if (roles.length === 0) {
        backendError = "后端未加载任何角色 — 检查 roles/coding/role.yml";
        return;
      }
      const r = await createSession("coding");
      sessionId = r.session_id;
      es = subscribeEvents(sessionId, eventHandlers);
    } catch (e: any) {
      backendError = String(e?.message || e);
    }
  });

  onDestroy(() => {
    es?.close();
    menuCleanup?.();
  });

  async function handleSubmit(text: string) {
    if (!sessionId || pending) return;
    items = [...items, { kind: "text", role: "user", text }];
    pending = true;
    try {
      await sendChat(sessionId, text);
    } catch (e: any) {
      items = [
        ...items,
        { kind: "text", role: "assistant", text: `[发送失败] ${e?.message || e}` },
      ];
      pending = false;
    }
  }

  // 左侧栏"新建任务":清空当前对话 + 重置输入框 + 重建一个 session。
  // 旧 session 继续留在后端(history 已经存到 sess.history),用户点旧任务还能回去看(未来 Phase B 接 selectTask)。
  async function handleNewTask() {
    if (!sessionId) return;
    try {
      const r = await createSession("coding");
      // 断开旧 SSE 流,绑到新 session 上
      es?.close();
      es = subscribeEvents(r.session_id, eventHandlers);
      sessionId = r.session_id;
      items = [];
      composerValue = "";
      pending = false;
      // 切回默认模型/工作目录,避免旧 session 的覆盖串过来
      modelLabel = DEFAULT_MODEL_LABEL;
      workspaceLabel = DEFAULT_WORKSPACE_LABEL;
    } catch (e: any) {
      console.warn("[atlas] 新建任务失败:", e);
      backendError = String(e?.message || e);
    }
  }

  function handleOpenSkills() {
    window.alert("「技能」功能正在开发中。\n\n当前技能已在后端 skills/ 目录,通过 LLM 工具 load_skill 自动加载;UI 入口将在 Phase B 提供。");
  }

  function handleOpenAutomation() {
    window.alert("「自动化」功能正在开发中。\n\n详见 docs/周期任务方案.md;预计在 MVP Week 4 上线。");
  }
</script>

<div class="flex h-full">
  <Sidebar
    bind:this={sidebar}
    on:newTask={handleNewTask}
    on:openSkills={handleOpenSkills}
    on:openAutomation={handleOpenAutomation}
  />

  <main class="flex flex-1 flex-col">
    {#if backendError}
      <div class="m-4 rounded border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
        后端连接失败:{backendError}
      </div>
    {/if}

    {#if items.length === 0}
      <Welcome
        on:template={(e) => (composerValue = e.detail.prompt)}
      />
    {:else}
      <ChatView {items} {pending} />
    {/if}

    <div class="flex items-end justify-center">
      <Composer
        bind:value={composerValue}
        disabled={!sessionId || pending}
        {modelLabel}
        {modelOptions}
        {workspaceLabel}
        on:submit={(e) => handleSubmit(e.detail.text)}
        on:selectModel={(e) => handleSelectModel(e.detail.model)}
        on:selectWorkspace={handleSelectWorkspace}
      />
    </div>
  </main>
</div>
