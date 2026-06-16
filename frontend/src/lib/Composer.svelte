<script lang="ts">
  // 底部输入区 = 多行输入 + 工具栏(附件 / 模型 / 麦克风 / 发送) + 第二行(运行环境 / 工作目录)
  import { createEventDispatcher, tick } from "svelte";

  export let value: string = "";
  export let disabled: boolean = false;
  export let modelLabel: string = "默认模型";
  export let modelOptions: string[] = []; // 候选模型;空数组时下拉禁用
  export let workspaceLabel: string = "选择文件夹(可选)"; // 当前工作目录覆盖的显示文本

  const dispatch = createEventDispatcher<{
    submit: { text: string };
    selectModel: { model: string };
    selectWorkspace: void;
  }>();
  let textarea: HTMLTextAreaElement;
  let modelMenuOpen = false;

  async function autoresize() {
    await tick();
    if (!textarea) return;
    textarea.style.height = "auto";
    textarea.style.height = Math.min(textarea.scrollHeight, 160) + "px";
  }
  $: if (value !== undefined) autoresize();

  function onKeydown(e: KeyboardEvent) {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      submit();
    }
  }

  function submit() {
    const text = value.trim();
    if (!text || disabled) return;
    dispatch("submit", { text });
    value = "";
    autoresize();
  }

  function pickModel(m: string) {
    modelMenuOpen = false;
    dispatch("selectModel", { model: m });
  }
</script>

<div class="w-full max-w-4xl px-6 pb-6">
  <div class="rounded-2xl border border-line bg-white shadow-sm">
    <textarea
      bind:this={textarea}
      bind:value
      on:keydown={onKeydown}
      placeholder="帮你重构函数、排查 bug、生成实现方案……"
      rows="1"
      class="block w-full resize-none rounded-t-2xl bg-transparent px-4 py-3 outline-none placeholder:text-ink-subtle"
      {disabled}
    ></textarea>

    <div class="flex items-center justify-between border-t border-line/70 px-3 py-2">
      <div class="flex items-center gap-1 text-ink-muted">
        <button class="rounded p-1.5 hover:bg-panel" title="斜杠命令">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M14 4 10 20"/></svg>
        </button>
        <button class="rounded p-1.5 hover:bg-panel" title="附件 / 图片">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 12 12 21a5.66 5.66 0 0 1-8-8l9-9a4 4 0 0 1 6 6L9 19a2 2 0 1 1-3-3l8-8"/></svg>
        </button>
      </div>

      <div class="flex items-center gap-2">
        <div class="relative">
          <button
            class="flex items-center gap-1 rounded px-2 py-1 text-xs text-ink-muted hover:bg-panel"
            title="模型选择"
            on:click={() => (modelMenuOpen = !modelMenuOpen)}
            disabled={modelOptions.length === 0}
          >
            {modelLabel}
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m6 9 6 6 6-6"/></svg>
          </button>
          {#if modelMenuOpen && modelOptions.length > 0}
            <ul class="absolute bottom-full right-0 mb-1 min-w-[160px] rounded border border-line bg-white py-1 text-xs shadow-md">
              {#each modelOptions as m}
                <li>
                  <button
                    class="block w-full px-3 py-1.5 text-left hover:bg-panel"
                    class:font-semibold={m === modelLabel}
                    on:click={() => pickModel(m)}
                  >
                    {m}
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
        </div>
        <button class="rounded p-1.5 text-ink-muted hover:bg-panel" title="麦克风 — 不做(§2.2)">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0M12 19v3"/></svg>
        </button>
        <button
          on:click={submit}
          {disabled}
          class="grid h-8 w-8 place-items-center rounded-full bg-brand text-white shadow-sm transition hover:bg-brand-dark disabled:cursor-not-allowed disabled:opacity-40"
          title="发送 (Enter)"
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4"><path d="M12 19V5M5 12l7-7 7 7"/></svg>
        </button>
      </div>
    </div>
  </div>

  <div class="mt-2 flex items-center gap-4 text-xs text-ink-subtle">
    <button class="flex items-center gap-1 hover:text-ink-muted">
      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/></svg>
      本地
      <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m6 9 6 6 6-6"/></svg>
    </button>
    <button
      class="flex items-center gap-1 hover:text-ink-muted"
      title="临时覆盖工作目录(只对当前会话生效)"
      on:click={() => dispatch("selectWorkspace")}
    >
      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>
      <span class="max-w-[260px] truncate">{workspaceLabel}</span>
      <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m6 9 6 6 6-6"/></svg>
    </button>
  </div>
</div>
