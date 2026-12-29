import react from "@vitejs/plugin-react";
import { loadEnv } from "vite";
import { defineConfig } from "vitest/config";

// Dev server proxies `/api` to the Go core so the SPA can use same-origin
// relative URLs in development, preview and behind nginx in Docker.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "");
  const target = env.VITE_API_PROXY || "http://localhost:8080";
  return {
    plugins: [react()],
    server: {
      port: 5173,
      host: "127.0.0.1",
      proxy: {
        "/api": { target, changeOrigin: true },
        "/webhooks": { target, changeOrigin: true },
        "/pay": { target, changeOrigin: true },
        "/widget.js": { target, changeOrigin: true },
      },
    },
    build: { outDir: "dist", sourcemap: false, chunkSizeWarningLimit: 900 },
    test: {
      environment: "node",
      include: ["src/**/*.test.ts"],
    },
  };
});
