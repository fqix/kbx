import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import wails from "@wailsio/runtime/plugins/vite";

export default defineConfig({
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  resolve: {
    alias: [
      { find: "@", replacement: `${import.meta.dirname}/src` },
      // monaco-worker-manager (under monaco-yaml) imports the editor worker by
      // its pre-0.56 path, which monaco-editor's exports map no longer allows
      { find: /^monaco-editor\/esm\/vs\//, replacement: "monaco-editor/" },
    ],
  },
  optimizeDeps: {
    // Dependencies only the YAML worker imports: the dev server only finds
    // those the app's pages import, and one found later reloads the page. The
    // CommonJS packages need converting; the editor worker (imported by its
    // old path, see the alias above) would otherwise be found on first use.
    include: [
      "monaco-yaml > path-browserify",
      "monaco-yaml > @vscode/l10n",
      "monaco-editor/esm/vs/editor/editor.worker.js",
    ],
  },
  build: {
    // dist/.gitkeep keeps the Go embed pattern valid; build-gui.sh clears old assets
    emptyOutDir: false,
  },
  plugins: [react(), tailwindcss(), wails("./bindings")],
});
