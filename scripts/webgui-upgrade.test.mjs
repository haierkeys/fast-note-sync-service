// Isolated Chromium smoke test. Mount the real version card, stubbing unrelated settings and HTTP.
// 隔离浏览器冒烟测试，加载真实版本卡片，仅模拟无关设置与 HTTP 接口。
import fs from 'node:fs'
import os from 'node:os'
import {spawn} from 'node:child_process'
import {once} from 'node:events'
import {createServer} from 'node:http'
import {strict as assert} from 'node:assert'
import test from 'node:test'
import {fileURLToPath} from 'node:url'

const root = fileURLToPath(new URL('../frontend/assets/', import.meta.url))
const settings = fs.readFileSync(root + fs.readdirSync(root).find(f => /^system-settings-.*\.js$/.test(f)), 'utf8')
const theme = settings.match(/from"\.\/(theme-switcher-[^"]+\.js)"/)[1]
const fixture = settings.slice(0, settings.indexOf(';') + 1) + `
import {E as DOM,T as ThemeProvider} from "./${theme}"
const j = () => ({setVersionInfo: ignore}), ignore = () => {}, H = () => ({openConfirmDialog: (_,__,fn) => fn()}),
  le = ignore, $e = ignore, X = ignore, ie = ignore, de = ignore, V = ignore, Ae = ignore, q = ignore
${settings.slice(settings.indexOf('const ns='), settings.indexOf('function is('))}
import {UpgradeContext, UpgradeHost} from "./fns-upgrade.js"

const events = []
window.confirmReload = () => events.push('reload')
localStorage.setItem('token','fixture')
const task = {id:'task-1', version:'1.2.3', phase:'downloading', downloaded:512, total:2048, cancellable:true}
let state = {phase:'idle',version:'1.2.2'}
let rejectCancelAsFailed = false
let returnAuthError = false
window.fetch = async (url, init) => {
  const {pathname, searchParams} = new URL(url)
  const expected = (ok) => { if (!ok) throw Error(pathname + ' invalid request') }
  const response = data => Response.json({code:1,data})
  if (pathname === '/api/version') return response({version:'1.2.2',versionIsNew:true,versionNewName:'1.2.3'})
  expected(init.headers.Authorization === 'Bearer fixture' && init.headers['X-Client'] === 'WebGui')
  events.push(pathname)
  if (returnAuthError) {
    return Response.json({code:308,status:false,message:'token expired'}, {status:401})
  }
  if (pathname.endsWith('/cancel')) {
    expected(init.method === 'POST' && searchParams.get('id') === state.id)
    if (rejectCancelAsFailed) {
      state = {...state, phase:'restarting', cancellable:false}
      return Response.json({code:0, status:false, details:['Upgrade is no longer cancellable'], data:state})
    }
    state = {...state,phase:'cancelled',cancellable:false}
  } else if (pathname.endsWith('/upgrade')) {
    expected(searchParams.get('version') === 'latest')
    state = {...task,id:'task-2',total:0}
  }
  return response(state)
}
const timer = window.setTimeout.bind(window)
window.setTimeout = (fn, ms, ...args) => timer(fn, ms === 750 || ms === 3000 || ms === 12000 ? 100 : ms, ...args)
const node = document.querySelector('main')
const root = DOM.createRoot(node)
let navigate
function Shell(){
  const [page, setPage] = s.useState('config')
  navigate = setPage
  return t.jsx(ThemeProvider,{children:t.jsx(UpgradeHost,{admin:true, page,
    children: page === 'config' ? t.jsx(ls,{}) : t.jsx('input',{defaultValue:'draft'})})})
}
root.render(t.jsx(Shell,{}))
const wait = async fn => {
  for (let i=0; i<60; i++) {
    if (fn()) return
    await new Promise(done => timer(done, 20))
  }
  throw Error(document.body.textContent+' '+fn.toString() + ' ' + node.textContent + ' ' + events)
}
const bar = () => node.querySelector('progress')
await wait(() => events.includes('/api/admin/upgrade/status'))
state = task
await wait(() => bar()?.position === 0.25 && node.textContent.includes('25%'))
node.querySelector('section button').click()
await wait(() => node.querySelector('aside progress')?.position === 0.25)
const icon = getComputedStyle(bar())
if (!icon.backgroundImage.includes('conic-gradient') || !icon.backgroundImage.includes('25%')) throw Error('ring: ' + icon.backgroundImage)
navigate('notes')
state = {...state,downloaded:1024}
await wait(() => bar()?.position === 0.5 && !node.querySelector('section'))
const draft = node.querySelector('input')
draft.value = 'unsaved'
const restore = node.querySelector('aside button')
restore.focus()
restore.click()
const dialog = node.querySelector('dialog')
await wait(() => dialog.matches(':modal') && dialog.contains(document.activeElement))
state = {...state,downloaded:1536}
await wait(() => dialog.querySelector('progress').position === 0.75)
dialog.requestClose()
await wait(() => !dialog.open && document.activeElement === restore)
restore.click()
dialog.querySelector('button[type=submit]').click()
await wait(() => !dialog.open && node.querySelector('aside progress')?.position === 0.75)
if (draft !== node.querySelector('input') || draft.value !== 'unsaved') throw Error('lost draft')
restore.click()
dialog.querySelector('button[type=button]').click()
await wait(() => !bar() && events.includes('/api/admin/upgrade/cancel'))
dialog.close()
navigate('config')
await wait(() => node.querySelector('button.group'))
node.querySelector('button.group').click()
await wait(() => bar()?.position === -1 && node.textContent.includes('512 B'))
state = {...state, phase:'restarting',cancellable:false}
await wait(() => !bar() && node.querySelectorAll('section button').length === 1)
state = {phase:'idle',version:'1.2.2'}
await wait(() => node.querySelector('section .text-destructive'))
if (events.includes('reload')) throw Error('premature reload')
state = {...task, phase:'restarting', cancellable:false}
await wait(() => !node.querySelector('section .text-destructive'))
state = {phase:'idle',version:task.version}
await wait(() => events.includes('reload'))
root.unmount()
// Verify code:0 failed cancel displays alert and persists across subsequent /status polls, and 401 halts polling
const second = DOM.createRoot(node)
rejectCancelAsFailed = true
state = {...task, id:'task-3', cancellable:true}
second.render(t.jsx(Shell,{}))
await wait(() => bar()?.position === 0.25)
const cancelBtn = [...node.querySelectorAll('section button')].find(b => /cancel|取消/i.test(b.textContent))
cancelBtn.click()
await wait(() => node.querySelector('[role=alert]'))
const pollsBefore = events.filter(e => e === '/api/admin/upgrade/status').length
await wait(() => events.filter(e => e === '/api/admin/upgrade/status').length >= pollsBefore + 2)
if (!node.querySelector('[role=alert]')) throw Error('cancelError cleared by status poll')
returnAuthError = true
const pollsAtAuthErr = events.length
await new Promise(done => timer(done, 350))
const pollsAfterAuthErr = events.length
await new Promise(done => timer(done, 300))
if (events.length !== pollsAfterAuthErr || pollsAfterAuthErr > pollsAtAuthErr + 2) throw Error('polling continued after 401')
second.unmount()
const count = events.length
await new Promise(done => timer(done, 300))
if (count !== events.length) throw Error('polling after unmount')
document.body.textContent='upgrade-test-passed'
`

test('server settings follows external and local tasks, cancellation and restart', {timeout: 12000}, async () => {
  const profile = fs.mkdtempSync(os.tmpdir() + '/fns-upgrade-test-')
  const server = createServer((req, res) => {
    if (req.url === '/') return res.end(`<!doctype html><main></main>
      <script>window.onerror = message => document.body.textContent = message</script>
      <script type=module>import('./fixture.js').catch(e=>document.body.textContent=e.stack)</script>`)
    res.setHeader('Content-Type','text/javascript')
    if (req.url === '/fns-upgrade.js') return res.end(fs.readFileSync(root+'fns-upgrade.js','utf8').replaceAll('window.location.reload()', 'window.confirmReload()'))
    if (req.url === '/fixture.js') return res.end(fixture)
    if (/^\/[a-zA-Z0-9_-]+\.js$/.test(req.url) && fs.existsSync(root + req.url)) return res.end(fs.readFileSync(root + req.url))
    res.writeHead(404).end()
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const browser = spawn(process.env.CHROME_BIN || 'chromium', [
    '--headless', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--user-data-dir=' + profile,
    '--dump-dom','--virtual-time-budget=4500','http://127.0.0.1:' + server.address().port
  ], {timeout: 10000})
  try {
    let html = '', errors = ''
    browser.stdout.on('data', chunk => html += chunk)
    browser.stderr.on('data', chunk => errors += chunk)
    await once(browser,'close')
    assert.match(html.slice(-900), /<body>upgrade-test-passed<\/body>/, html.slice(-1000) || errors.slice(-800))
  } finally {
    server.close()
    fs.rmSync(profile, {recursive:true, force:true})
  }
})
