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
    alias: { "@": `${import.meta.dirname}/src` },
  },
  optimizeDeps: {
    // CommonJS packages the YAML worker imports: the dev server only converts
    // those it finds from the app's pages, which don't import the worker's
    include: ["monaco-yaml > path-browserify", "monaco-yaml > @vscode/l10n"],
  },
  build: {
    // dist/.gitkeep keeps the Go embed pattern valid; build-gui.sh clears old assets
    emptyOutDir: false,
  },
  plugins: [react(), tailwindcss(), wails("./bindings")],
});
