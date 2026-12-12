import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import tailwindcss from "@tailwindcss/vite";
import { viteSingleFile } from "vite-plugin-singlefile";

export default defineConfig({
  base: "./",
  plugins: [tailwindcss(), viteSingleFile()],
  resolve: { dedupe: ["antd", "echarts", "react", "react-dom"] },
  server: {
    fs: {
      allow: [
        fileURLToPath(new URL(".", import.meta.url)),
        fileURLToPath(new URL("../web/src/features/dashboard", import.meta.url)),
        fileURLToPath(new URL("../web/src/shared", import.meta.url)),
        fileURLToPath(new URL("../web/src/theme.ts", import.meta.url)),
        fileURLToPath(new URL("../web/src/ledger.module.css", import.meta.url)),
      ],
    },
  },
  build: { reportCompressedSize: false },
});
