import { createHash } from 'node:crypto'
import { readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'

/** Writes /sw.js: the service worker with the list of files it must keep. */
function serviceWorker(): Plugin {
  return {
    name: 'reverb-service-worker',
    apply: 'build',
    generateBundle(_opts, bundle) {
      const here = (p: string) => fileURLToPath(new URL(p, import.meta.url))
      const source = readFileSync(here('./sw/sw.js'), 'utf8')
      const built = Object.keys(bundle).filter((f) => !f.endsWith('.html') && !f.endsWith('.map'))
      const fixed = readdirSync(here('./public')).filter((f) => /\.(svg|png|webmanifest)$/.test(f))
      const assets = [...built, ...fixed].map((f) => `/${f}`).sort()
      const hash = createHash('sha256').update(source)
      for (const f of Object.values(bundle)) hash.update(f.fileName).update(f.type === 'chunk' ? f.code : f.source)
      this.emitFile({
        type: 'asset',
        fileName: 'sw.js',
        source: source
          .replace("'__VERSION__'", JSON.stringify(hash.digest('hex').slice(0, 12)))
          .replace('= __ASSETS__', `= ${JSON.stringify(assets)}`),
      })
    },
  }
}

// https://vite.dev/config/
export default defineConfig({
  plugins: [react(), serviceWorker()],
})
