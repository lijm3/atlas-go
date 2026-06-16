/** @type {import('tailwindcss').Config} */
export default {
  content: ["./index.html", "./src/**/*.{svelte,ts,js}"],
  theme: {
    extend: {
      colors: {
        // 参考 MTC 配色:整体浅色 + 紫色品牌色 + 深灰边框
        brand: {
          DEFAULT: "#7c3aed",  // 紫色 - 标题渐变的 "Coding"
          light: "#a78bfa",
          dark: "#5b21b6",
        },
        ink: {
          DEFAULT: "#1f2937",  // 主文本
          muted: "#6b7280",    // 次要文本
          subtle: "#9ca3af",   // 占位/灰字
        },
        panel: "#f9fafb",      // 左栏底色
        line: "#e5e7eb",       // 分割线/边框
      },
      fontFamily: {
        sans: [
          "system-ui",
          "-apple-system",
          "Segoe UI",
          "Microsoft YaHei",
          "PingFang SC",
          "Hiragino Sans GB",
          "sans-serif",
        ],
      },
    },
  },
  plugins: [],
}
