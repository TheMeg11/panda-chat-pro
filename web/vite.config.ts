import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath } from "node:url";
import { readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { extname, join } from "node:path";
import { brotliCompressSync, constants as zc, gzipSync } from "node:zlib";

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

/** Pre-compresses text assets (brotli q11 + gzip -9) at build time. The Go
    server sends the .br/.gz twin as-is — zero CPU per request, ~70% less
    egress for the JS/CSS bundle. index.html is templated per request, so it
    is compressed on the fly instead. */
function precompress() {
  const exts = new Set([".js", ".css", ".svg", ".json", ".webmanifest", ".txt", ".xml"]);
  const walk = (dir: string): string[] =>
    readdirSync(dir).flatMap((f) => {
      const p = join(dir, f);
      return statSync(p).isDirectory() ? walk(p) : [p];
    });
  return {
    name: "pc-precompress",
    apply: "build" as const,
    closeBundle() {
      for (const file of walk(outDir)) {
        if (!exts.has(extname(file))) continue;
        const raw = readFileSync(file);
        if (raw.length < 1024) continue;
        const br = brotliCompressSync(raw, { params: { [zc.BROTLI_PARAM_QUALITY]: 11, [zc.BROTLI_PARAM_SIZE_HINT]: raw.length } });
        const gz = gzipSync(raw, { level: 9 });
        if (br.length < raw.length * 0.9) writeFileSync(file + ".br", br);
        if (gz.length < raw.length * 0.9) writeFileSync(file + ".gz", gz);
      }
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), cleanOutDir(), precompress()],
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
