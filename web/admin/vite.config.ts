import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// API 서버가 /admin/ 에서 dist/를 정적 파일로 낸다. 개발 서버(npm run dev)는 API를 localhost:8080으로 넘긴다.
export default defineConfig({
  base: "/admin/",
  plugins: [react()],
  server: { proxy: { "/admin/api": "http://localhost:8080", "/admin/auth": "http://localhost:8080" } },
  test: { environment: "jsdom", setupFiles: ["./src/test-setup.ts"] },
});
