<script lang="ts">
  // 欢迎页 = 大标题 + 模板卡。空状态点卡片把 prompt 抛给父组件填入输入框。
  import { createEventDispatcher, onMount } from "svelte";
  import { listRoleTemplates, type RoleTemplate } from "./api";

  export let role: string = "coding";

  // 本地兜底:后端 templates.yml 加载失败或返回空时用这套
  const FALLBACK: RoleTemplate[] = [
    {
      icon: "🔍",
      title: "代码审查",
      description: "对当前修改跑一次 review,聚焦正确性 bug",
      prompt: "请对当前工作目录的未提交修改做一次 code review,聚焦正确性 bug。",
    },
    {
      icon: "🐞",
      title: "排查 bug",
      description: "粘贴 stack trace,定位根因并给出修复方案",
      prompt: "我遇到这个错误:\n```\n<在此粘贴 stack trace>\n```\n请分析根因并给出修复方案。",
    },
    {
      icon: "🛠",
      title: "重构函数",
      description: "提取重复逻辑、改名、拆分长函数",
      prompt: "请帮我重构 <文件路径>:<函数名>,目标:可读性 + 单一职责。",
    },
    {
      icon: "📦",
      title: "新增功能",
      description: "给一个特性描述,生成实现方案与编辑清单",
      prompt: "我想新增功能:<描述需求>。请先给出实现方案,再列出需要新增/修改的文件清单。",
    },
  ];

  let templates: RoleTemplate[] = FALLBACK;

  onMount(async () => {
    try {
      const list = await listRoleTemplates(role);
      // 后端没有配 templates.yml 时返回空列表 — 保留兜底
      if (list.length > 0) templates = list;
    } catch (e) {
      // 后端没起 / 解析失败 — 静默用兜底
      console.warn("[atlas] 加载模板失败,使用本地兜底:", e);
    }
  });

  const dispatch = createEventDispatcher<{ template: { prompt: string } }>();

  function pickTemplate(t: RoleTemplate) {
    dispatch("template", { prompt: t.prompt });
  }
</script>

<section class="flex flex-1 flex-col items-center justify-center px-8 py-12">
  <h1 class="text-5xl font-medium tracking-tight">
    <span class="text-ink">atlas</span>
    <span class="brand-gradient">More Than Coding</span>
    <sup class="ml-2 align-super text-xs font-bold tracking-wider text-brand-light">BETA</sup>
  </h1>
  <p class="mt-3 text-ink-muted">编程 + 架构 + DevOps,一个角色顶 N 个工具</p>

  <div class="mt-12 grid w-full max-w-5xl grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
    {#each templates as t}
      <button
        class="group flex flex-col items-start gap-3 rounded-xl border border-line bg-white p-5 text-left transition hover:-translate-y-0.5 hover:border-brand-light hover:shadow-md"
        on:click={() => pickTemplate(t)}
      >
        <span class="text-3xl">{t.icon}</span>
        <div>
          <div class="font-medium text-ink">{t.title}</div>
          <div class="mt-1 text-xs leading-relaxed text-ink-muted">{t.description}</div>
        </div>
      </button>
    {/each}
  </div>
</section>
