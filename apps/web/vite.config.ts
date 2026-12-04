import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const API = process.env.UNPILOT_API ?? "http://127.0.0.1:8080";
const GATEWAY = process.env.UNPILOT_GATEWAY ?? "http://127.0.0.1:8081";

// Layer 3 (ARCHITECTURE.md §6.3): the IDE page may only connect to its own
// origin. In dev the API and gateway are proxied under /api and /gw, so
// 'self' covers them (and Vite's HMR socket). script-src needs
// 'unsafe-inline' in dev only, for the React Refresh preamble; production CSP
// lives in infra/caddy/Caddyfile.
const devCSP = [
  "default-src 'self'",
  "script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'",
  "connect-src 'self'",
  "frame-src 'self' blob:",
  "img-src 'self' data: blob:",
  "style-src 'self' 'unsafe-inline'",
  "font-src 'self' data:",
  "worker-src 'self' blob:",
  "object-src 'none'",
  "base-uri 'none'",
  "frame-ancestors 'none'",
].join("; ");

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    strictPort: true,
    headers: { "Content-Security-Policy": devCSP },
    proxy: {
      "/api": { target: API, changeOrigin: false, rewrite: (p) => p.replace(/^\/api/, "") },
      "/gw": { target: GATEWAY, ws: true, changeOrigin: false, rewrite: (p) => p.replace(/^\/gw/, "") },
    },
  },
  build: {
    target: "es2022",
    chunkSizeWarningLimit: 4000,
  },
  worker: { format: "es" },
});
