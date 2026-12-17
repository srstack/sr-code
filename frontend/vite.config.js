import { fileURLToPath } from 'node:url';
import vue from '@vitejs/plugin-vue';
import { defineConfig } from 'vite';

export default defineConfig({
  plugins: [vue()],
  define: { "process.env.NODE_ENV": JSON.stringify("production") },
  build: {
    outDir: fileURLToPath(new URL('../internal/web/static/components', import.meta.url)),
    emptyOutDir: true,
    lib: {
      entry: fileURLToPath(new URL('./src/workspace.js', import.meta.url)),
      formats: ['es'],
      fileName: () => 'workspace.js',
      cssFileName: 'workspace',
    },
  },
});
