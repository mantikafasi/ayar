import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

// In development, `npm run dev` proxies the API to a running `ayar serve`.
const target = process.env.AYAR_DEV_TARGET ?? 'http://127.0.0.1:8080'

export default defineConfig(({ mode }) => {
  const demo = mode === 'demo'
  return {
    plugins: [svelte()],
    // Demo build: a fake in-page server with sample data, no backend needed.
    resolve: demo
      ? { alias: [{ find: /^\.\/lib\/demo-hook$/, replacement: fileURLToPath(new URL('./src/demo/mock.ts', import.meta.url)) }] }
      : {},
    server: {
      proxy: {
        '/ui/api': target,
        '/ui/events': target,
        '/v1': { target, ws: true },
      },
    },
    base: demo ? './' : '/',
    build: { outDir: demo ? 'dist-demo' : 'dist', emptyOutDir: true, assetsInlineLimit: 0 },
  }
})
