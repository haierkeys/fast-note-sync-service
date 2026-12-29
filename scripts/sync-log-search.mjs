// Add a keyword search box to the sync log page in the compiled WebGUI.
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
  'zh-CN': ['搜索日志…', '匹配'],
  'zh-TW': ['搜尋日誌…', '比對'],
  en: ['Search logs…', 'Matches'],
  ja: ['ログを検索…', '一致'],
  ko: ['로그 검색…', '일치'],
  ru: ['Поиск по журналу…', 'Совпадения']
}
for (const [locale, [placeholder, matches]] of Object.entries(labels)) {
  const prefix = locale === 'en' ? 'en' : locale
  updateChunk(prefix, source => {
    const addKey = (key, value) => {
      if (source.includes(JSON.stringify(key))) return
      const anchor = source.match(/"ui\.syncLog\.client":"[^"]*"/)
      assert.ok(anchor, locale + ' missing ui.syncLog.client')
      source = source.replace(anchor[0], anchor[0] + ',' + JSON.stringify(key) + ':' + JSON.stringify(value))
    }
    addKey('ui.syncLog.searchPlaceholder', placeholder)
    addKey('ui.syncLog.searchMatches', matches)
    return source
  })
}

updateChunk('sync-log-manager', source => {
  function replaceOnce(from, to) {
    assert.equal(source.split(from).length, 2, 'Unexpected WebGUI structure: ' + from.slice(0, 90))
    source = source.replace(from, to)
  }
  if (!source.includes('ui.syncLog.searchPlaceholder')) {
    // Forward keyword to /api/sync-logs.
    replaceOnce(
      'const{vault:i,type:c,action:d,page:o=1,pageSize:m=20}=e,x=new URLSearchParams({page:o.toString(),pageSize:m.toString()});i&&x.append("vault",i),c&&x.append("type",c),d&&x.append("action",d);',
      'const{vault:i,type:c,action:d,keyword:k,page:o=1,pageSize:m=20}=e,x=new URLSearchParams({page:o.toString(),pageSize:m.toString()});i&&x.append("vault",i),c&&x.append("type",c),d&&x.append("action",d),k&&x.append("keyword",k);'
    )
    // Search input state, debounced applied keyword and match count.
    replaceOnce(
      '[h,p]=s.useState([]),[y,L]=s.useState(!1),[k,S]=s.useState([]),[C,F]=s.useState(e||"all"),[z,E]=s.useState("all"),[M,A]=s.useState("all"),[P,B]=s.useState(1),[T,$]=s.useState(1),I=s.useCallback(()=>{L(!0),x({vault:"all"===C?void 0:C,type:"all"===z?void 0:z,action:"all"===M?void 0:M,page:P,pageSize:20},e=>{var s;p(e.list||[]);const a=(null==(s=e.pager)?void 0:s.totalRows)||0;$(Math.max(1,Math.ceil(a/20))),L(!1)},()=>{L(!1)})},[x,C,z,M,P]);s.useEffect(()=>{u(e=>S(e))},[u]),s.useEffect(()=>{I()},[I]),s.useEffect(()=>{e&&e!==C?(F(e),B(1)):e||"all"===C||(F("all"),B(1))},[e,C]);',
      '[h,p]=s.useState([]),[y,L]=s.useState(!1),[k,S]=s.useState([]),[C,F]=s.useState(e||"all"),[z,E]=s.useState("all"),[M,A]=s.useState("all"),[P,B]=s.useState(1),[T,$]=s.useState(1),[kw,setKw]=s.useState(""),[kwA,setKwA]=s.useState(""),[matchTotal,setMatchTotal]=s.useState(0),I=s.useCallback(()=>{L(!0),x({vault:"all"===C?void 0:C,type:"all"===z?void 0:z,action:"all"===M?void 0:M,keyword:kwA||void 0,page:P,pageSize:20},e=>{var s;p(e.list||[]);const a=(null==(s=e.pager)?void 0:s.totalRows)||0;setMatchTotal(a),$(Math.max(1,Math.ceil(a/20))),L(!1)},()=>{L(!1)})},[x,C,z,M,P,kwA]);s.useEffect(()=>{u(e=>S(e))},[u]),s.useEffect(()=>{I()},[I]),s.useEffect(()=>{const t=setTimeout(()=>{setKwA(kw),B(1)},250);return()=>clearTimeout(t)},[kw]),s.useEffect(()=>{e&&e!==C?(F(e),B(1)):e||"all"===C||(F("all"),B(1))},[e,C]);'
    )
    // Search box in the toolbar before the vault selector.
    replaceOnce(
      'className:"flex flex-wrap items-center gap-3 w-full lg:w-auto",children:[i.jsx("div",{className:"flex flex-col gap-1.5 min-w-[140px]",children:',
      'className:"flex flex-wrap items-center gap-3 w-full lg:w-auto",children:[i.jsxs("div",{className:"flex items-center gap-2",children:[i.jsx("input",{type:"search","aria-label":d("ui.syncLog.searchPlaceholder"),placeholder:d("ui.syncLog.searchPlaceholder"),value:kw,onChange:e=>setKw(e.target.value),onKeyDown:e=>{e.nativeEvent.isComposing||"Escape"===e.key&&(e.stopPropagation(),setKw(""))},className:"rounded-xl h-10 bg-card border border-border px-3 text-sm w-[200px] focus:outline-none focus:ring-2 focus:ring-primary/30"}),kwA&&i.jsx("span",{className:"text-xs text-muted-foreground whitespace-nowrap",children:d("ui.syncLog.searchMatches")+" "+matchTotal})]}),i.jsx("div",{className:"flex flex-col gap-1.5 min-w-[140px]",children:'
    )
    // Reset filters also clears the keyword.
    replaceOnce(
      '("all"!==C||"all"!==z||"all"!==M)&&"border-primary/50 text-primary bg-primary/5"),onClick:()=>{F("all"),E("all"),A("all"),B(1)},',
      '("all"!==C||"all"!==z||"all"!==M||kw)&&"border-primary/50 text-primary bg-primary/5"),onClick:()=>{F("all"),E("all"),A("all"),setKw(""),setKwA(""),B(1)},'
    )
  }
  for (const marker of ['ui.syncLog.searchPlaceholder', 'setMatchTotal(a)', 'keyword:kwA||void 0',
    'setTimeout(()=>{setKwA(kw),B(1)},250)', 'type:"search"']) {
    assert.ok(source.includes(marker), 'missing marker ' + marker)
  }
  return source
})

// Merge our cache-busting entries into the existing import map.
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
console.log(check ? 'WebGUI sync-log search patch OK' : 'WebGUI sync-log search patched')
