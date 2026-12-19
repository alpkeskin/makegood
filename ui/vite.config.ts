import { tanstackStart } from "@tanstack/react-start/plugin/vite"
import tailwindcss from "@tailwindcss/vite"
import viteReact from "@vitejs/plugin-react"
import { defineConfig } from "vite"

// While developing, a makegood server answers everything that is not the UI.
const server = process.env.MAKEGOOD_URL ?? "http://127.0.0.1:7979"

export default defineConfig({
  resolve: { tsconfigPaths: true },
  plugins: [
    tailwindcss(),
    // The Go program serves static files, so there is no server of its own.
    tanstackStart({ spa: { enabled: true } }),
    viteReact(),
  ],
  build: { license: { fileName: "licenses.md" } }, // goes into the release
  server: { proxy: { "/v1": server, "/session": server } },
})
