import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath } from "node:url";
import { readdirSync, rmSync } from "node:fs";
import { join } from "node:path";

const src = fileURLToPath(new URL("./src", import.meta.url));
const backend = process.env.PC_BACKEND ?? "http://127.0.0.1:8090";
const outDir = fileURLToPath(new URL("../server/public", import.meta.url));

/** Empties the Go embed dir before a build but keeps the tracked .gitkeep
    (the Go build needs the directory to exist even in a fresh clone). */
function cleanOutDir() {
  return {
    name: "pc-clean-outdir",
    apply: "build" as const,
    buildStart() {
      try {
        for (const f of readdirSync(outDir)) if (f !== ".gitkeep") rmSync(join(outDir, f), { recursive: true, force: true });
      } catch {
        /* first build */
      }
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), cleanOutDir()],
  resolve: {
    alias: [
      { find: "next/link", replacement: `${src}/compat/link.tsx` },
      { find: "next/navigation", replacement: `${src}/compat/navigation.ts` },
      { find: /^@\//, replacement: `${src}/` },
    ],
  },
  build: {
    // the Go binary embeds this directory
    outDir,
    emptyOutDir: false,
    assetsDir: "assets",
    sourcemap: false,
    chunkSizeWarningLimit: 900,
  },
  server: {
    host: "0.0.0.0",
    allowedHosts: true,
    proxy: {
      "/api": { target: backend, changeOrigin: false },
      "/ws": { target: backend, ws: true },
    },
  },
});
