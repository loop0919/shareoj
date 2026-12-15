// From web/, run bun scripts/build-cli-preview.mjs after changing the Markdown
// renderer or its styles. Keep plain go build and the installed CLI offline.
import { readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const build = await Bun.build({
  entrypoints: ['app/utils/problem-markdown.ts'],
  target: 'browser',
  minify: true,
  metafile: true,
})
if (build.outputs.length !== 1) throw new Error('Expected one Markdown module')

// Bun may hoist a dependency or leave it nested after an incremental install.
// Read the innermost package's license and keep its install path out of the bundle.
const packages = new Set()
for (const path of Object.keys(build.metafile.inputs)) {
  const directory = path.match(/^(?:.+\/)?node_modules\/(?:@[^/]+\/)?[^/]+/)?.[0]
  if (directory) packages.add(directory)
}
const licenses = new Set()
for (const directory of packages) {
  const file = readdirSync(directory).find(name => /^license\b/i.test(name))
  const name = directory.slice(directory.lastIndexOf('node_modules/'))
  licenses.add(name + '\n' + readFileSync(directory + '/' + file, 'utf8'))
}
const module = await build.outputs[0].text()
const katex = 'node_modules/katex/dist/'
const css = readFileSync(katex + 'katex.min.css', 'utf8')
  .replace(/src:url\((fonts\/[^)]+\.woff2)\)[^}]+/g, (_, font) =>
    'src:url(data:font/woff2;base64,' + readFileSync(katex + font).toString('base64') + ') format("woff2")')
if (css.includes('url(fonts/')) throw new Error('Missing embedded KaTeX fonts')

function save(name, content) {
  writeFileSync('../cli/preview/' + name + '.gz', gzipSync(content, { level: 9 }))
}
save('markdown.js', '/*!\n' + [...licenses].sort().join('\n').replaceAll('*/', '* /') + '\n*/\n' + module)
save('markdown.css', [css, ...['main', 'editor'].map(name =>
  readFileSync('app/assets/css/' + name + '.css', 'utf8'))].join('\n'))
