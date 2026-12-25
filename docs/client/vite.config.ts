import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { gappPreloadPlugin } from "@gapp/client/vite";

const serverUrl = process.env.GAPP_SERVER_URL ?? "http://localhost:8080";

export default defineConfig({
  plugins: [react(), gappPreloadPlugin({ serverUrl })],
  server: {
    proxy: {
      "/rpc": serverUrl,
      "/__preload": serverUrl,
    },
  },
  build: {
    outDir: "../server/public",
    emptyOutDir: true,
  },
});
