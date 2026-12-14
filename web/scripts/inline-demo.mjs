// Turns dist-demo/ into one self-contained file: dist-demo/demo.html.
import { readFileSync, writeFileSync } from 'node:fs'

const dir = new URL('../dist-demo/', import.meta.url)
let html = readFileSync(new URL('index.html', dir), 'utf8')
html = html.replace(/<script type="module" crossorigin src="\.\/(assets\/[^"]+\.js)"><\/script>/g, (_, f) =>
  '<script type="module">' + readFileSync(new URL(f, dir), 'utf8').replaceAll('</script', '<\\/script') + '</script>')
html = html.replace(/<link rel="stylesheet" crossorigin href="\.\/(assets\/[^"]+\.css)">/g, (_, f) =>
  '<style>' + readFileSync(new URL(f, dir), 'utf8') + '</style>')
html = html.replace('<title>Ayar</title>', '<title>Ayar demo</title>\n    <meta name="description" content="Ayar dashboard with sample data: three apps, settings and per-scope overrides, actions, stats, alerts, history, users. Runs in the browser with no server.">')
if (/src="\.\/assets|href="\.\/assets/.test(html)) throw new Error('an asset was not inlined')
writeFileSync(new URL('demo.html', dir), html)
console.log('wrote dist-demo/demo.html', html.length, 'bytes')
