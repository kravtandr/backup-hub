import { defineConfig } from 'vite'
export default defineConfig({
  build: { outDir: 'static/dist', emptyOutDir: true, sourcemap: false },
  server: { host: '127.0.0.1', port: 5173, strictPort: true },
})
