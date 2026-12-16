import { build } from 'esbuild'
import { zipSync } from 'fflate'
import { readFileSync, writeFileSync } from 'node:fs'
import { basename } from 'node:path'

const icons = {}
const names = `layout-dashboard box terminal globe settings server log-out user-round
  cpu memory-stick arrow-up-down hard-drive activity gauge radio clock refresh-cw
  chevron-down chevron-right arrow-down arrow-up arrow-right chart-no-axes-combined
  calendar-days timer network shield-check shield lock-keyhole eye eye-off
  mouse-pointer-click circle-help external-link plus x search eraser clipboard copy
  maximize minimize panel-top key-round folder file-text download upload trash-2
  pencil square-terminal save check circle-alert power square-arrow-out-up-right
  bell sliders-horizontal circle-dot rows-3 pause play rotate-cw unplug panels-top-left
  expand type minus swatch-book command align-left menu circle-check triangle-alert
  columns-2 rows-2 arrow-left`
  .trim()
  .split(/\s+/)
for (const name of names) {
  const svg = readFileSync('node_modules/lucide-static/icons/' + name + '.svg', 'utf8')
  icons[name] = svg
    .slice(svg.indexOf('>', svg.indexOf('<svg')) + 1, svg.lastIndexOf('</svg>'))
    .trim()
    .replace(/\s+/g, ' ')
}
const { outputFiles } = await build({
  entryPoints: ['web/app.js', 'web/app.css'],
  outdir: 'public',
  format: 'esm',
  target: 'es2021',
  minify: true,
  bundle: true,
  splitting: true,
  write: false,
  legalComments: 'none',
  charset: 'utf8',
  plugins: [
    {
      name: 'icons',
      setup(b) {
        b.onResolve({ filter: /^app:icons$/ }, () => ({ path: 'icons', namespace: 'app' }))
        b.onLoad({ filter: /.*/, namespace: 'app' }, () => ({
          contents: 'export default ' + JSON.stringify(icons),
        }))
      },
    },
  ],
})
const assets = Object.fromEntries(outputFiles.map((f) => [basename(f.path), f.contents]))
assets['mark.svg'] = readFileSync('web/mark.svg')
assets['licenses.txt'] = Buffer.from(
  ['lucide-static', '@xterm/xterm', '@xterm/addon-fit', '@xterm/addon-search', 'fflate']
    .map((pkg) => pkg + '\n' + readFileSync('node_modules/' + pkg + '/LICENSE', 'utf8'))
    .join('\n\n'),
)
const packed = zipSync(assets, { level: 9, mtime: new Date(1980, 0, 1) })
writeFileSync('public/assets.zip', packed)
console.log('public/assets.zip', packed.length, 'bytes')
