import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";

// 开发期(npm run dev):前端跑在 5173,后端跑在 8765,所有 API 路径 proxy 过去。
// 生产期(npm run build):产物在 ./dist,FastAPI 直接挂载,无需 proxy。
const DEV_BACKEND = "http://127.0.0.1:8765";

export default defineConfig({
  plugins: [svelte()],
  // 用相对路径,这样产物可被 PyWebView 通过 http://host:port/ 加载
  base: "./",
  server: {
    port: 5173,
    proxy: {
      "/health": DEV_BACKEND,
      "/roles": DEV_BACKEND,
      "/chat": DEV_BACKEND,
      "/events": { target: DEV_BACKEND, changeOrigin: true, ws: false },
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
  },
});
