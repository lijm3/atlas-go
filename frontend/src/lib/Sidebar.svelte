<script lang="ts">
  // 左侧栏 — 三段式:全局入口 / 任务列表 / 底部用户。
  // tasks 通过 listTasks 从后端拉;父组件可通过 export 的 refresh() 主动刷新
  // (例如 agent_done 后让任务态(in_progress→completed)即时反映)。
  import { createEventDispatcher, onMount, onDestroy } from "svelte";
  import { listTasks, patchTask, type TaskInfo } from "./api";

  export let activeNav: "tasks" | "skills" | "automation" = "tasks";
  export let userName: string = "本地用户";

  const dispatch = createEventDispatcher<{
    newTask: void;
    selectTask: { id: number };
    openSkills: void;
    openAutomation: void;
  }>();

  let tasks: TaskInfo[] = [];
  let loading = false;
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  export async function refresh() {
    loading = true;
    try {
      tasks = await listTasks();
    } catch (e) {
      console.warn("[atlas] 加载任务失败:", e);
    } finally {
      loading = false;
    }
  }

  async function markCompleted(id: number, ev: MouseEvent) {
    ev.stopPropagation();
    try {
      await patchTask(id, { status: "completed" });
      await refresh();
    } catch (e) {
      console.warn("[atlas] 标记完成失败:", e);
    }
  }

  function statusGlyph(s: string): string {
    return ({ pending: "○", in_progress: "◐", completed: "●" } as Record<string, string>)[s] || "·";
  }

  function statusClass(s: string): string {
    return (
      {
        pending: "text-ink-subtle",
        in_progress: "text-brand",
        completed: "text-ink-muted line-through",
      } as Record<string, string>
    )[s] || "text-ink-muted";
  }

  onMount(() => {
    refresh();
    // 兜底轮询(队友/钩子可能后台改任务,SSE 暂时没接 task_changed)
    pollTimer = setInterval(refresh, 10_000);
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
  });

  // 顶部菜单(PyWebView)经 window CustomEvent 通知新建任务
  function bindMenuEvents() {
    const handler = () => dispatch("newTask");
    window.addEventListener("atlas:new-task", handler);
    return () => window.removeEventListener("atlas:new-task", handler);
  }
  onMount(bindMenuEvents);
</script>

<aside
  class="flex h-full w-60 flex-col border-r border-line bg-panel text-sm"
>
  <!-- 顶部菜单(参考图的 "MTC|编辑|帮助") -->
  <div class="flex items-center gap-2 border-b border-line px-3 py-2 text-ink">
    <span
      class="grid h-7 w-7 place-items-center rounded bg-brand text-white shadow-sm"
      aria-hidden="true"
    >
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2">
        <path d="M3 21V8l9-5 9 5v13" />
        <path d="M9 21V12h6v9" />
      </svg>
    </span>
    <span class="font-semibold">atlas</span>
  </div>

  <!-- 全局入口 -->
  <nav class="px-2 pt-3">
    <button
      class="group flex w-full items-center justify-between rounded px-2 py-2 hover:bg-white"
      title="新建任务 (Ctrl+N)"
      on:click={() => dispatch("newTask")}
    >
      <span class="flex items-center gap-2">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
          <path d="M12 5v14M5 12h14" />
        </svg>
        新建任务
      </span>
      <span class="text-xs text-ink-subtle">Ctrl·N</span>
    </button>

    <button
      class="flex w-full items-center gap-2 rounded px-2 py-2 hover:bg-white"
      class:bg-white={activeNav === "skills"}
      on:click={() => dispatch("openSkills")}
    >
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
        <path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2zM22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z" />
      </svg>
      技能
    </button>
    <button
      class="flex w-full items-center gap-2 rounded px-2 py-2 hover:bg-white"
      class:bg-white={activeNav === "automation"}
      on:click={() => dispatch("openAutomation")}
    >
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
        <circle cx="12" cy="12" r="9" />
        <path d="M12 7v5l3 2" />
      </svg>
      自动化
    </button>
  </nav>

  <!-- 任务列表 -->
  <div class="mt-4 flex-1 overflow-y-auto px-2">
    <div
      class="flex items-center justify-between px-2 pb-1 text-xs uppercase tracking-wider text-ink-subtle"
    >
      <span>任务列表 {tasks.length > 0 ? `(${tasks.length})` : ""}</span>
      <div class="flex gap-1">
        <button title="刷新" class="rounded p-1 hover:bg-white" on:click={refresh} disabled={loading}>
          <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M3 12a9 9 0 0 1 15-6.7L21 8M21 3v5h-5M21 12a9 9 0 0 1-15 6.7L3 16M3 21v-5h5"/></svg>
        </button>
      </div>
    </div>

    <!-- 角色分组(MVP 只有 coding) -->
    <div class="px-2">
      <div
        class="flex items-center justify-between rounded px-1 py-1 text-ink-muted"
      >
        <span class="flex items-center gap-1.5">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>
          coding
        </span>
        <button
          title="在此角色下新建任务"
          class="rounded p-0.5 hover:bg-white"
          on:click={() => dispatch("newTask")}
        >
          <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 5v14M5 12h14"/></svg>
        </button>
      </div>

      {#if tasks.length === 0}
        <div class="pl-5 pt-1 text-ink-subtle text-xs italic">
          {loading ? "加载中..." : "暂无任务"}
        </div>
      {:else}
        <ul class="pl-2 pt-1 space-y-0.5">
          {#each tasks as t (t.id)}
            <li
              class="group flex items-center gap-1.5 rounded px-1.5 py-1 hover:bg-white cursor-pointer"
              on:click={() => dispatch("selectTask", { id: t.id })}
              title={t.description || t.subject}
            >
              <span class={"text-base " + statusClass(t.status)}>{statusGlyph(t.status)}</span>
              <span class={"flex-1 truncate text-xs " + statusClass(t.status)}>
                #{t.id} {t.subject}
              </span>
              {#if t.status !== "completed"}
                <button
                  class="hidden group-hover:inline rounded px-1 text-[10px] text-ink-subtle hover:text-brand"
                  title="标记完成"
                  on:click={(e) => markCompleted(t.id, e)}
                >
                  ✓
                </button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  </div>

  <!-- 底部用户 -->
  <div class="border-t border-line px-3 py-3">
    <div class="flex items-center gap-2">
      <span class="grid h-7 w-7 place-items-center rounded-full bg-line text-ink-muted">
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/></svg>
      </span>
      <span class="truncate text-ink-muted">{userName}</span>
    </div>
  </div>
</aside>
