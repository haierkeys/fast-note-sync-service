import {r as s,j as t,m as useTranslation,B as c,o as r,n,p as l} from "./theme-switcher-NWyspDzs.js"
export const UpgradeContext = s.createContext(null)
const ringCSS = "\n@property --fns-sheen-x {\n  syntax: \"<percentage>\";\n  inherits: true;\n  initial-value: -16%;\n}\n\n@keyframes fns-bar-sweep {\n  0% { --fns-sheen-x: -16%; }\n  20%, 100% { --fns-sheen-x: 116%; }\n}\n\n.fns-upgrade-line[value] {\n  appearance: none;\n  height: 8px;\n  border: 0;\n  border-radius: 8px;\n  overflow: clip;\n  background: var(--border);\n}\n\n.fns-upgrade-line[value]::-webkit-progress-bar {\n  background: transparent;\n}\n\n.fns-upgrade-line[value]::-webkit-progress-value {\n  border-radius: inherit;\n  background-color: #3478df;\n}\n\n.fns-upgrade-line[value]::-moz-progress-bar {\n  border-radius: inherit;\n  background-color: #3478df;\n}\n\n@media (prefers-reduced-motion: no-preference) and (forced-colors: none) {\n  .fns-upgrade-line[value] {\n    --fns-bar-highlight: linear-gradient(\n      90deg,\n      transparent calc(var(--fns-sheen-x) - 16%),\n      rgb(255 255 255 / 85%) var(--fns-sheen-x),\n      transparent calc(var(--fns-sheen-x) + 16%)\n    );\n\n    animation: fns-bar-sweep 1s linear infinite;\n  }\n\n  .fns-upgrade-line[value]::-webkit-progress-value {\n    background-image: var(--fns-bar-highlight);\n  }\n\n  .fns-upgrade-line[value]::-moz-progress-bar {\n    background-image: var(--fns-bar-highlight);\n  }\n}\n\n.fns-upgrade-dialog {\n  margin: auto; padding: 1.25rem; width: min(26rem, calc(100vw - 2rem)); overflow-wrap: anywhere;\n}\n.fns-upgrade-dialog:modal { display: grid; gap: .8rem; overscroll-behavior: contain; }\n.fns-upgrade-dialog::backdrop { background: rgb(0 0 0 / 45%); overflow: hidden; overscroll-behavior: contain; }\n.fns-upgrade-float:has(+ .fns-upgrade-dialog:modal) { opacity: 0; }\n.fns-upgrade-float {\n  position: fixed; z-index: 60; inset-inline-end: 1rem; bottom: max(1rem, env(safe-area-inset-bottom));\n  display: flex; align-items: center; flex-wrap: wrap; gap: .65rem; padding: .8rem;\n  width: min(26rem, calc(100vw - 2rem)); overflow-wrap: anywhere;\n}\n.fns-upgrade-float > div:first-of-type { min-width: min(10rem, 100%); }\n.fns-upgrade-float > div:last-child { margin-inline-start: auto; }\n.fns-upgrade-ring { position: relative; display: grid; align-self: flex-start; place-items: center; block-size: 1lh; color: var(--primary); }\n.fns-upgrade-ring progress {\n  appearance: none; width: 1rem; height: 1rem; border-radius: 50%; color: inherit;\n  border: 2px solid transparent; background-origin: border-box; background-clip: border-area;\n  background-image: conic-gradient(currentColor var(--fill), color-mix(in srgb, currentColor 20%, transparent) 0);\n}\n.fns-upgrade-ring progress::-webkit-progress-bar { display:none; }\n.fns-upgrade-ring progress::-moz-progress-bar { background: transparent; }\n.fns-upgrade-ring span { position: absolute; width: 4px; height: 4px; background: currentColor; border-radius: 50%; }\n@supports not (background-clip: border-area) {\n  .fns-upgrade-ring progress { border: 0; mask-image: radial-gradient(circle closest-side, transparent 70%, black 75%); }\n}\n@media (prefers-reduced-motion: no-preference) {\n  .fns-upgrade-ring progress:indeterminate { animation: fns-upgrade-spin 1s linear infinite; }\n  .fns-upgrade-ring span { animation: fns-upgrade-pulse .7s ease-in-out infinite alternate; }\n}\n@media (forced-colors: active) {\n  .fns-upgrade-ring progress { forced-color-adjust: none; background-image: conic-gradient(CanvasText var(--fill),Canvas 0); }\n}\n@keyframes fns-upgrade-spin { to { transform: rotate(1turn); } }\n@keyframes fns-upgrade-pulse { from { opacity: .4; transform: scale(.8); } to { opacity: 1; } }\n"
function useServerUpgrade(admin, page) {
  const {t: translate, i18n} = useTranslation()
  const language = i18n.language
  const [minimized, minimize] = s.useState(false)
  const [dismissed, dismiss] = s.useState(false)
  const [dialogOpen, setDialogOpen] = s.useState(false)
  const atCard = page === 'config' || page === 'dashboard'
  const floating = minimized || !atCard
  const background = s.useRef(floating)
  background.current = floating
  const labels = {
    'zh-CN': ['准备升级', '正在解压', '等待服务重启', '升级已取消', '升级失败', '正在重新连接', '未能确认新版本', '取消失败', '最小化'],
    'zh-TW': ['準備升級', '正在解壓縮', '等待服務重新啟動', '已取消升級', '升級失敗', '正在重新連線', '無法確認新版本', '取消失敗', '最小化'],
    en: ['Preparing upgrade', 'Extracting', 'Waiting for restart', 'Upgrade cancelled', 'Upgrade failed', 'Reconnecting', 'New version not confirmed', 'Cancellation failed', 'Minimize'],
    ja: ['更新の準備中', '展開中', '再起動を待っています', '更新をキャンセルしました', '更新に失敗しました', '再接続中', '新しいバージョンを確認できません', 'キャンセルに失敗しました', '最小化'],
    ko: ['업데이트 준비 중', '압축 해제 중', '다시 시작 대기 중', '업데이트 취소됨', '업데이트 실패', '다시 연결 중', '새 버전을 확인할 수 없음', '취소 실패', '최소화'],
    ru: ['Подготовка обновления', 'Распаковка', 'Ожидание перезапуска', 'Обновление отменено', 'Ошибка обновления', 'Переподключение', 'Новая версия не подтверждена', 'Ошибка отмены', 'Свернуть']
  }
  const [preparing, extracting, restarting, cancelled, failed, retry, mismatch, cancelError, minimizeLabel] =
    labels[language] || labels[language?.split('-')[0]] || labels.en
  const [snapshot, show] = s.useState(null)
  const action = s.useRef(null)
  const dialog = s.useRef(null)
  const active = phase => ['preparing', 'downloading', 'extracting', 'restarting'].includes(phase)

  s.useEffect(() => {
    if (!admin) return
    let closed = false, timer, request, last, pending = false
    function schedule() {
      clearTimeout(timer)
      if (closed) return
      if (typeof document !== 'undefined' && document.hidden && !active(last?.phase)) return
      timer = setTimeout(run, active(last?.phase) ? 750 : background.current ? 12000 : 3000)
    }
    function publish(next) {
      if (active(next.phase) && !active(last?.phase)) {
        dismiss(false)
        minimize(false)
      }
      if (active(last?.phase) && !active(next.phase)) next = {...next, observed: true}
      if (last?.observed && last.id === next.id) next = {...next, observed: true}
      if (next.cancelError === undefined && last?.cancelError && last.id && last.id === next.id && active(next.phase)) {
        next = {...next, cancelError: true}
      }
      last = next
      show(next)
    }
    async function run(command = 'status', id = '') {
      const token = localStorage.getItem('token')
      if (closed || !token || pending) return
      clearTimeout(timer)
      request?.abort()
      const controller = request = new AbortController()
      const poll = command === 'status'
      pending = !poll
      if (command === 'start') {
        dismiss(false)
        publish({phase: 'preparing'})
      }
      if (command === 'cancel') publish({...last, cancellable: false, cancelError: false})
      const endpoint = command === 'start' ? '?version=latest' :
        poll ? '/status' : '/cancel?id=' + encodeURIComponent(id)
      const timeout = setTimeout(() => controller.abort(), poll ? 6000 : 60000)
      try {
        const apiBase = String(n.API_URL || '').replace(/\/+$/, '')
        const response = await fetch(r(apiBase + '/api/admin/upgrade' + endpoint), {
          signal: controller.signal,
          method: command === 'cancel' ? 'POST' : 'GET',
          headers: l({token, includeContentType: false, includeDomain: false}),
          cache: 'no-store'
        })
        const result = await response.json().catch(() => ({}))
        if (closed || controller !== request) return
        const authFailed = response.status === 401 || response.status === 403 || result.code === 411 || (result.code >= 306 && result.code <= 315)
        if (authFailed) {
          if (command === 'start') publish({phase: 'failed'})
          closed = true
          return
        }
        const data = result.data
        const okCode = result.status !== false && result.code > 0 && result.code < 100
        if (!response.ok || !okCode || !data?.phase) {
          // A different admin may have started the upgrade or crossed the cancellation boundary.
          // 另一管理员可能已开始升级，或任务刚刚进入不可取消阶段。
          if (!poll && data?.id && active(data.phase)) {
            publish({...data, cancelError: command === 'cancel'})
            return
          }
          throw new Error('Upgrade request rejected')
        }
        // The old process remains healthy while downloading. Verify the running version.
        // 下载时旧进程仍可响应，只有新进程返回目标版本才能确认升级。
        if (data.phase === 'idle') {
          if (last?.version && active(last.phase)) {
            if (data.version?.replace(/^v/i, '') === last.version.replace(/^v/i, '')) {
              if (background.current) {
                publish({...last, phase: 'completed', retry: false, cancellable: false})
                return
              }
              closed = true
              window.location.reload()
              return
            }
            publish({phase: 'mismatch', version: last.version})
          }
        } else {
          publish(data)
        }
      } catch {
        if (closed || controller !== request) return
        if (command === 'start') publish({phase: 'failed'})
        else if (command === 'cancel') publish({...last, cancelError: true})
        else if (active(last?.phase)) publish({...last, retry: true, cancellable: false})
      } finally {
        clearTimeout(timeout)
        if (!closed && controller === request) {
          pending = false
          schedule()
        }
      }
    }
    const onVisibility = () => {
      if (typeof document !== 'undefined' && !document.hidden && !closed && !pending) void run()
    }
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibility)
    action.current = run
    void run()
    return () => {
      closed = true
      action.current = null
      clearTimeout(timer)
      request?.abort()
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [admin])

  const busy = active(snapshot?.phase)
  const start = () => action.current?.('start')
  if (!admin || !snapshot) return {start, busy: false, panel: null}
  const {phase, version, downloaded, total, cancellable, id} = snapshot
  const title = snapshot.retry ? retry : ({
    preparing, extracting, restarting, cancelled, failed, mismatch,
    completed: translate("ui.common.success"),
    downloading: translate('ui.common.downloading'), current: translate('ui.system.alreadyLatest')
  })[phase]
  const bytes = size => size < 1024 ? size + ' B' : size < 1048576 ?
    (size / 1024).toFixed(1) + ' KiB' : (size / 1048576).toFixed(1) + ' MiB'
  const progress = phase === 'downloading' && !snapshot.retry
  const detail = progress && (total > 0 ?
    Math.min(100, Math.floor(100 * downloaded / total)) + '% · ' + bytes(downloaded) + ' / ' + bytes(total) :
    bytes(downloaded))
  const cancel = busy && cancellable && id && t.jsx(c, {type: 'button', variant: 'outline', size: 'sm',
    onClick: () => { void action.current?.('cancel', id) }, children: translate('ui.common.cancel')})
  const error = snapshot.cancelError && t.jsx('span', {role: 'alert', className: 'text-destructive', children: cancelError})
  const makeHeading = live => t.jsx('span', {role: live ? 'status' : undefined, className: phase === 'failed' || phase === 'mismatch' ? 'text-destructive' : 'font-medium',
    children: title + (version ? ' · ' + version : '')})
  const meter = { 'aria-label': title, max: total > 0 ? total : 1,
    value: progress && total > 0 ? Math.min(total, downloaded) : undefined }
  const summary = detail && t.jsx('div', {className: 'text-xs text-muted-foreground font-mono', children: detail})
  const refresh = phase === 'completed' && t.jsx(c, {size: 'sm', type: 'button',
    onClick: () => window.location.reload(), children: translate('ui.common.refresh')})
  const panel = !floating && !dismissed && t.jsxs('section', {className: 'rounded-xl border border-border bg-muted/50 p-3 space-y-2', children: [
    t.jsxs('div', {className: 'flex flex-wrap items-center justify-between gap-2', children: [
      makeHeading(true),
      t.jsxs('div', {className: 'flex gap-2', children: [
        busy && t.jsx(c, {type: 'button', variant: 'ghost', size: 'sm', onClick: () => minimize(true), children: minimizeLabel}),
        cancel, refresh,
        !busy && t.jsx(c, {type: 'button', variant: 'ghost', size: 'sm', onClick: () => dismiss(true), children: translate('ui.common.close')})
      ]})
    ]}),
    progress && t.jsx('progress', {...meter, className: 'w-full fns-upgrade-line'}), summary, error
  ]})
  const percent = meter.value === undefined ? 25 : Math.min(100, 100 * meter.value / meter.max)
  const notification = t.jsxs('aside', {
    'aria-label': translate('ui.system.upgrade'), className: 'fns-upgrade-float bg-card text-card-foreground border border-border rounded-xl shadow-lg text-sm',
    children: [
      busy && t.jsxs('span', {className: 'fns-upgrade-ring text-xs', children: [
        t.jsx('progress', {...meter, style: {'--fill': percent + '%'}}),
        t.jsx('span', {'aria-hidden': true})
      ]}),
      t.jsxs('div', {className: 'flex-1 min-w-0', children: [
        t.jsx('div', {className: 'text-xs text-muted-foreground', children: translate('ui.system.upgrade')}),
        makeHeading(!dialogOpen), summary, error
      ]}),
      t.jsxs('div', {className: 'flex gap-1', children: [
        busy && t.jsx(c, {type: 'button', variant: 'ghost', size: 'sm', children: language === 'zh-CN' ? '恢复弹窗' : language === 'zh-TW' ? '還原視窗' : translate('ui.common.restore'),
          'aria-haspopup': 'dialog', onClick: () => { setDialogOpen(true); dialog.current?.showModal() }}),
        cancel, refresh,
        !busy && t.jsx(c, {type: 'button', variant: 'ghost', size: 'sm',
          onClick: () => dismiss(true), children: translate('ui.common.close')})
      ]})
    ]})
  // Keep the invoking button mounted so closing the native dialog returns focus to it.
  // 保留原通知按钮，让浏览器在关闭弹窗后恢复焦点。
  const notice = floating && !dismissed && (busy || snapshot.observed) && t.jsxs(t.Fragment, {children: [
    notification,
    t.jsxs('dialog', {ref: dialog, 'aria-labelledby': 'fns-upgrade-title',
      onClose: () => setDialogOpen(false),
      className: 'fns-upgrade-dialog bg-card text-card-foreground rounded-xl border border-border shadow-lg', children: [
        t.jsx('h1', {id: 'fns-upgrade-title', className: 'text-lg font-bold', children: translate('ui.system.upgrade')}),
        makeHeading(dialogOpen),
        busy && t.jsx('progress', {...meter, className: 'w-full fns-upgrade-line'}),
        summary, error,
        t.jsxs('form', {method: 'dialog', className: 'flex flex-wrap justify-end gap-2', children: [
          t.jsx(c, {type: 'submit', autoFocus: true, variant: 'ghost', size: 'sm',
            children: busy ? minimizeLabel : translate('ui.common.close')}),
          cancel, refresh
        ]})
      ]})
  ]})
  return {start, busy, panel, notice}
}
export function UpgradeHost({admin, page, children}) {
  const upgrade = useServerUpgrade(admin, page)
  return t.jsxs(UpgradeContext.Provider, {value: upgrade, children: [t.jsx('style', {children: ringCSS}), children, upgrade.notice]})
}
