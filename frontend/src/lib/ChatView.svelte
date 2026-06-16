<script lang="ts">
  // 对话流 — Round 2:文本气泡 + 工具卡片(折叠展示 input/output)
  type ToolItem = {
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
  type TextItem = {
    kind: "text";
    role: "user" | "assistant";
    text: string;
    streaming?: boolean;
  };
  type Item = TextItem | ToolItem;

  export let items: Item[] = [];
  export let pending: boolean = false;

  // 折叠状态:per-tool-id;默认折叠
  let expanded: Record<string, boolean> = {};
  function toggle(id: string) {
    expanded = { ...expanded, [id]: !expanded[id] };
  }

  function statusColor(status?: string): string {
    switch (status) {
      case "DONE":
      case "CHANGED":
        return "text-emerald-600";
      case "NO_CHANGE":
        return "text-ink-muted";
      case "ERROR":
      case "BLOCKED":
        return "text-red-600";
      default:
        return "text-ink-muted";
    }
  }

  function previewInput(input: any): string {
    if (input == null) return "";
    try {
      const s = typeof input === "string" ? input : JSON.stringify(input);
      return s.length > 80 ? s.slice(0, 80) + "…" : s;
    } catch {
      return String(input);
    }
  }

  function prettyInput(input: any): string {
    try {
      return JSON.stringify(input, null, 2);
    } catch {
      return String(input);
    }
  }
</script>

<section class="flex-1 overflow-y-auto px-8 py-8">
  <div class="mx-auto flex max-w-4xl flex-col gap-4">
    {#each items as item, i (i)}
      {#if item.kind === "text"}
        <div class="flex gap-3" class:justify-end={item.role === "user"}>
          {#if item.role === "assistant"}
            <span class="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-brand text-white">
              A
            </span>
          {/if}
          <div
            class="max-w-[80%] whitespace-pre-wrap rounded-2xl px-4 py-2.5 text-sm leading-relaxed"
            class:bg-brand={item.role === "user"}
            class:text-white={item.role === "user"}
            class:bg-panel={item.role === "assistant"}
            class:text-ink={item.role === "assistant"}
          >
            {item.text}
            {#if item.streaming}
              <span class="inline-block h-3 w-1.5 animate-pulse bg-ink-muted ml-0.5"></span>
            {/if}
          </div>
          {#if item.role === "user"}
            <span class="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-line text-ink-muted">
              U
            </span>
          {/if}
        </div>
      {:else}
        <!-- 工具卡片 -->
        <div class="flex gap-3">
          <span class="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-line text-xs text-ink-muted">
            🔧
          </span>
          <div class="flex-1 rounded-xl border border-line bg-white text-sm">
            <button
              type="button"
              class="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-panel"
              on:click={() => toggle(item.id)}
            >
              <span class="text-ink-muted">{expanded[item.id] ? "▾" : "▸"}</span>
              <span class="font-mono text-ink">{item.name}</span>
              <span class="truncate text-xs text-ink-muted">({previewInput(item.input)})</span>
              <span class="ml-auto text-xs {statusColor(item.status)}">
                {#if item.pending}
                  执行中…
                {:else}
                  {item.status ?? ""}
                  {#if item.durationMs != null}
                    <span class="ml-1 text-ink-subtle">{item.durationMs}ms</span>
                  {/if}
                {/if}
              </span>
            </button>
            {#if expanded[item.id]}
              <div class="border-t border-line px-3 py-2 space-y-2">
                <div>
                  <div class="mb-1 text-xs text-ink-muted">input</div>
                  <pre class="overflow-x-auto rounded bg-panel p-2 text-xs leading-snug">{prettyInput(item.input)}</pre>
                </div>
                {#if item.output != null}
                  <div>
                    <div class="mb-1 text-xs text-ink-muted">output</div>
                    <pre class="max-h-72 overflow-auto rounded bg-panel p-2 text-xs leading-snug whitespace-pre-wrap">{item.output}</pre>
                  </div>
                {/if}
                {#if item.error}
                  <div>
                    <div class="mb-1 text-xs text-red-600">error</div>
                    <pre class="overflow-x-auto rounded bg-red-50 p-2 text-xs leading-snug text-red-700">{item.error}</pre>
                  </div>
                {/if}
              </div>
            {/if}
          </div>
        </div>
      {/if}
    {/each}

    {#if pending}
      <div class="flex gap-3">
        <span class="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-brand text-white">A</span>
        <div class="rounded-2xl bg-panel px-4 py-2.5 text-ink-muted">
          <span class="inline-flex gap-1">
            <span class="h-2 w-2 animate-bounce rounded-full bg-ink-subtle" style="animation-delay:0ms"></span>
            <span class="h-2 w-2 animate-bounce rounded-full bg-ink-subtle" style="animation-delay:150ms"></span>
            <span class="h-2 w-2 animate-bounce rounded-full bg-ink-subtle" style="animation-delay:300ms"></span>
          </span>
        </div>
      </div>
    {/if}
  </div>
</section>
