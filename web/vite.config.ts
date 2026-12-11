import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import path from "node:path";

const apiTarget = process.env.CONDUIT_API_TARGET || "http://127.0.0.1:8318";

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: path.resolve(__dirname, "../internal/ui/dist"),
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    host: "127.0.0.1",
    port: 8319,
    strictPort: true,
    proxy: {
      "/api": apiTarget,
      "/status": apiTarget,
      "/ui/overrides": apiTarget,
    },
  },
});
