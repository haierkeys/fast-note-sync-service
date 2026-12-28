// Add a device-name column to the note history dialog and the sync log table
// in the compiled WebGUI.
// Run after scripts/sync-direction-ui.mjs; use --check to verify without writing.
import fs from 'node:fs'
import {createHash} from 'node:crypto'
import {brotliCompressSync, brotliDecompressSync, gzipSync, gunzipSync} from 'node:zlib'
import {strict as assert} from 'node:assert'
import {fileURLToPath} from 'node:url'

const root = fileURLToPath(new URL('../frontend/', import.meta.url))
const check = process.argv.includes('--check')
const assets = fs.readdirSync(root + 'assets')
const files = new Map()
const imports = {}

function updateChunk(prefix, transform) {
  const matches = assets.filter(f => f.startsWith(prefix + '-') && f.endsWith('.js'))
  let asset = matches.length === 1 ? matches[0] : null
  if (!asset && matches.length > 1) {
    const dictionaries = matches.filter(f => fs.readFileSync(root + '/assets/' + f, 'utf8').includes('ui.common.title'))
    if (dictionaries.length === 1) asset = dictionaries[0]
  }
  assert.ok(asset, prefix + ' matched ' + matches.length + ' chunks: ' + matches.join(','))
  const path = '/assets/' + asset
  const content = transform(fs.readFileSync(root + path, 'utf8'))
  files.set(path, content)
  imports[path] = path + '?v=' + createHash('sha256').update(content).digest('hex').slice(0, 12)
}

const labels = {
  'zh-CN': '设备名称',
  'zh-TW': '裝置名稱',
  en: 'Device name',
  ja: 'デバイス名',
  ko: '기기 이름',
  ru: 'Имя устройства'
}
for (const [locale, label] of Object.entries(labels)) {
  const prefix = locale === 'en' ? 'en' : locale
  updateChunk(prefix, source => {
    const addKey = (key, anchorPattern) => {
      if (source.includes(JSON.stringify(key))) return
      const anchor = source.match(anchorPattern)
      assert.ok(anchor, locale + ' missing anchor ' + anchorPattern)
      source = source.replace(anchor[0], anchor[0] + ',' + JSON.stringify(key) + ':' + JSON.stringify(label))
    }
    addKey('ui.history.deviceName', /"ui\.history\.clientSource":"[^"]*"/)
    addKey('ui.syncLog.deviceName', /"ui\.syncLog\.client":"[^"]*"/)
    return source
  })
}

updateChunk('note-manager', source => {
  function replaceOnce(from, to) {
    assert.equal(source.split(from).length, 2, 'Unexpected WebGUI structure: ' + from.slice(0, 80))
    source = source.replace(from, to)
  }
  if (!source.includes('ui.history.deviceName')) {
    replaceOnce(
      'a.jsx(ae,{children:u("ui.history.clientSource")}),a.jsx(ae,{children:u("ui.common.updatedAt")})',
      'a.jsx(ae,{children:u("ui.history.clientSource")}),a.jsx(ae,{children:u("ui.history.deviceName")}),a.jsx(ae,{children:u("ui.common.updatedAt")})'
    )
    replaceOnce(
      'colSpan:4,className:"text-center py-8 text-muted-foreground",children:u("ui.history.loading")',
      'colSpan:5,className:"text-center py-8 text-muted-foreground",children:u("ui.history.loading")'
    )
    replaceOnce(
      'colSpan:4,className:"text-center py-8 text-muted-foreground",children:u("ui.history.noHistory")',
      'colSpan:5,className:"text-center py-8 text-muted-foreground",children:u("ui.history.noHistory")'
    )
    replaceOnce(
      'be(e.clientName)]})})}),a.jsx(ne,{className:"text-muted-foreground",children:e.createdAt?',
      'be(e.clientName)]})})}),a.jsx(ne,{className:"text-muted-foreground",children:e.clientName||u("ui.common.na")}),a.jsx(ne,{className:"text-muted-foreground",children:e.createdAt?'
    )
  }
  assert.ok(source.includes('ui.history.deviceName'))
  assert.ok(source.includes('children:e.clientName||u("ui.common.na")}),a.jsx(ne,{className:"text-muted-foreground",children:e.createdAt?'))
  return source
})

updateChunk('sync-log-manager', source => {
  function replaceOnce(from, to) {
    assert.equal(source.split(from).length, 2, 'Unexpected WebGUI structure: ' + from.slice(0, 80))
    source = source.replace(from, to)
  }
  if (!source.includes('ui.syncLog.deviceName')) {
    replaceOnce(
      'g("ui.syncLog.client")]})}),i.jsx(S,{className:"w-[100px] whitespace-nowrap shrink-0",children:g("ui.syncLog.status")})',
      'g("ui.syncLog.client")]})}),i.jsx(S,{scope:"col",className:"w-[140px] whitespace-nowrap shrink-0",children:g("ui.syncLog.deviceName")}),i.jsx(S,{className:"w-[100px] whitespace-nowrap shrink-0",children:g("ui.syncLog.status")})'
    )
    replaceOnce(
      'children:e.clientType||e.clientName||g("ui.common.na")})})})}),i.jsx(F,{className:"whitespace-nowrap shrink-0",children:(r=e.status',
      'children:e.clientType||e.clientName||g("ui.common.na")})})})}),i.jsx(F,{className:"whitespace-nowrap text-muted-foreground shrink-0",children:e.clientName||g("ui.common.na")}),i.jsx(F,{className:"whitespace-nowrap shrink-0",children:(r=e.status'
    )
  }
  assert.ok(source.includes('ui.syncLog.deviceName'))
  assert.ok(source.includes('children:e.clientName||g("ui.common.na")}),i.jsx(F,{className:"whitespace-nowrap shrink-0",children:(r=e.status'))
  return source
})

// Merge our cache-busting entries into the existing import map, keeping any
// entries installed by scripts/sync-direction-ui.mjs.
const index = fs.readFileSync(root + '/index.html', 'utf8')
const marker = '<script type="module"'
const mapPattern = /<script type="importmap" id="sync-directions">(.*?)<\/script>\s*/
const existing = index.match(mapPattern)
const merged = existing ? JSON.parse(existing[1]).imports ?? {} : {}
Object.assign(merged, imports)
const map = '<script type="importmap" id="sync-directions">' + JSON.stringify({imports: merged}) + '</script>'
assert.ok(index.includes(marker))
const nextIndex = existing
  ? index.replace(mapPattern, map + '\n  ')
  : index.replace(marker, map + '\n  ' + marker)
files.set('/index.html', nextIndex)

for (const [path, text] of files) {
  const file = root + path
  if (!check) {
    fs.writeFileSync(file, text)
    fs.writeFileSync(file + '.br', brotliCompressSync(text))
    fs.writeFileSync(file + '.gz', gzipSync(text, {level: 9}))
  }
  assert.equal(fs.readFileSync(file, 'utf8'), text, path)
  assert.equal(brotliDecompressSync(fs.readFileSync(file + '.br')).toString(), text, path)
  assert.equal(gunzipSync(fs.readFileSync(file + '.gz')).toString(), text, path)
}
console.log(check ? 'WebGUI device column patch OK' : 'WebGUI device column patched')
