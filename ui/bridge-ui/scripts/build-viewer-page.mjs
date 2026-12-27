// Builds the page `bridge-viewer` fills in (cmd/bridge-viewer), as one HTML file with the
// viewer's script and nothing else in it:
//
//   node scripts/build-viewer-page.mjs <where to write viewer.html>
//
// The command replaces the four placeholders below. Each stands alone on its line, so a
// value that happens to hold a placeholder's words is never replaced twice.
import { build } from 'esbuild'
import { mkdir, writeFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const [destination] = process.argv.slice(2)
if (!destination) {
  console.error('usage: node scripts/build-viewer-page.mjs <viewer.html>')
  process.exit(2)
}
const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const { outputFiles: [script] } = await build({
  entryPoints: [resolve(root, 'src/viewerKit/page.ts')],
  bundle: true,
  format: 'iife',
  minify: true,
  target: 'es2022',
  legalComments: 'inline',
  write: false,
  logLevel: 'warning',
})
// Either would end or hide the rest of an inline script.
const inline = script.text.replaceAll('</script', '<\\/script').replaceAll('<!--', '<\\!--')

const page = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<!--viewer:title-->
<style>html,body{margin:0;height:100%;overflow:hidden;background:#fbf6ec}#viewer{height:100dvh}</style>
</head>
<body>
<main id="viewer"></main>
<!--viewer:description-->
<!--viewer:archive-->
<script>${inline}</script>
<!--viewer:script-->
</body>
</html>
`
await mkdir(dirname(resolve(destination)), { recursive: true })
await writeFile(destination, page)
console.log(`viewer page: ${(page.length / 1024).toFixed(0)} KB in ${destination}`)
