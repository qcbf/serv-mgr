import { $, $$, esc, icon, modal, confirmAction, toast, writeClipboardText } from './ui.js'

const endpoint = '/api/terminal/tmux'
const layouts = [
  ['even-horizontal', '左右均分'],
  ['even-vertical', '上下均分'],
  ['main-horizontal', '上方主窗格'],
  ['main-vertical', '左侧主窗格'],
  ['tiled', '平铺'],
]

function button(op, label, { image, iconOnly, id, cls, pressed, disabled } = {}) {
  return `<button type="button" data-tmux-op="${op}"${id ? ` data-id="${esc(id)}"` : ''}
    ${cls ? ` class="${cls}"` : ''}${pressed === undefined ? '' : ` aria-pressed="${pressed}"`}
    ${disabled ? ' disabled' : ''}${iconOnly ? ` aria-label="${label}" title="${label}"` : ''}>
    ${image ? icon(image, 15) : ''}${iconOnly ? '' : label}</button>`
}

const activeWindow = (session) => session?.windows.find((window) => window.active)
const activePane = (window) => window?.panes.find((pane) => pane.active)

function windows(session) {
  return `<div class="tmux-windows" role="group" aria-label="tmux 窗口">${session.windows
    .map(
      (window) => `<button type="button" data-tmux-op="select-window" data-id="${esc(window.id)}"
        aria-pressed="${window.active}" aria-label="窗口 ${window.index} · ${esc(window.name)}" title="${esc(window.name)}">
        <span class="tmux-index">${window.index}</span><span class="tmux-window-name">${esc(window.name)}</span></button>`,
    )
    .join('')}</div>`
}

function paneLabel(pane) {
  return `窗格 ${pane.index} · ${pane.command || 'Shell'}${pane.dead ? '（已退出）' : ''}`
}

function paneMap(window) {
  const panes = window.zoomed ? window.panes.filter((pane) => pane.active) : window.panes
  const percent = (n, size) => Math.min(100, (100 * n) / Math.max(1, size))
  return `<div class="tmux-pane-map" role="group" aria-label="窗格布局">${panes
    .map((pane) => {
      const left = window.zoomed ? 0 : percent(pane.left, window.width)
      const top = window.zoomed ? 0 : percent(pane.top, window.height)
      const width = window.zoomed ? 100 : percent(pane.width, window.width)
      const height = window.zoomed ? 100 : percent(pane.height, window.height)
      return `<button type="button" data-tmux-op="select-pane" data-id="${esc(pane.id)}" aria-pressed="${pane.active}"
        aria-label="${esc(paneLabel(pane))}" title="${esc(`${paneLabel(pane)} · ${pane.width} × ${pane.height}`)}"
        style="--left:${left}%;--top:${top}%;--width:${width}%;--height:${height}%">
        <b class="tmux-index">${pane.index}</b><span>${esc(pane.command || 'Shell')}</span></button>`
    })
    .join('')}</div>`
}

function sessionRows(sessions, selected) {
  if (!sessions.length) return '<p class="tmux-empty muted">暂无会话。新建会话后，断开终端仍可继续运行。</p>'
  return `<div class="tmux-sessions">${sessions
    .map(
      (
        s,
      ) => `<button type="button" data-tmux-op="browse-session" data-id="${esc(s.id)}" aria-pressed="${s.id === selected.id}" title="${esc(s.name)}">
      ${icon('terminal', 15)}<span class="tmux-session-name">${esc(s.name)}</span>
      <small><i class="${s.attached ? 'attached' : ''}"></i>${s.attached ? `${s.attached} 个连接` : '已分离'}</small></button>`,
    )
    .join('')}</div>`
}

function sessionTools(session, connected) {
  return `<div class="tmux-actions">
    ${button('attach', connected ? '切到终端' : '连接', { image: 'arrow-right', cls: 'primary', id: session.id })}
    ${connected ? button('detach', '分离', { image: 'unplug', id: session.id }) : ''}
    ${button('rename-session', '重命名会话', { image: 'pencil', iconOnly: true, cls: 'bare' })}
    ${button('mouse', '鼠标模式', { image: 'mouse-pointer-click', pressed: session.mouse })}
    ${button('kill-session', '结束会话', { image: 'trash-2', iconOnly: true, cls: 'danger tmux-icon' })}
    </div>`
}

function paneTools(window) {
  const pane = activePane(window)
  if (!pane) return ''
  const multiple = window.panes.length > 1
  return `<section class="tmux-section">
    <div class="tmux-section-title"><h3>窗格 <small>${window.panes.length}</small></h3>
      ${
        multiple
          ? `<select data-tmux-op="select-pane" aria-label="切换活动窗格">${window.panes
              .map(
                (other) =>
                  `<option value="${esc(other.id)}"${other.active ? ' selected' : ''}>${esc(paneLabel(other))}</option>`,
              )
              .join('')}</select>`
          : ''
      }
    </div>
    ${paneMap(window)}
    <div class="tmux-pane-info">
      <span title="${esc(pane.path)}">${esc(pane.path || paneLabel(pane))}</span><span>${pane.width} × ${pane.height}</span>
    </div>
    <div class="tmux-actions">
      ${button('split-h', '左右拆分', { image: 'columns-2' })}
      ${button('split-v', '上下拆分', { image: 'rows-2' })}
      ${button('zoom-pane', window.zoomed ? '恢复大小' : '放大窗格', { image: window.zoomed ? 'minimize' : 'maximize', disabled: !multiple })}
    </div>
    ${
      multiple
        ? `<div class="tmux-actions" role="group" aria-label="调整窗格">
        <span class="muted">调整边界</span>
        ${[
          ['L', 'arrow-left', '左'],
          ['R', 'arrow-right', '右'],
          ['U', 'arrow-up', '上'],
          ['D', 'arrow-down', '下'],
        ]
          .map(([id, image, dir]) =>
            button('resize-pane', `向${dir}调整 5 格`, {
              id,
              image,
              iconOnly: true,
              disabled: window.zoomed,
            }),
          )
          .join('')}
        ${button('swap-pane', '与上一窗格交换', { image: 'arrow-up-down', iconOnly: true, disabled: window.zoomed })}
      </div>`
        : ''
    }
    <div class="tmux-actions">
      ${button('capture-pane', '查看回滚', { image: 'file-text' })}
      ${button('clear-history', '清空回滚', { image: 'eraser' })}
      ${button('kill-pane', '关闭窗格', { image: 'x' })}
    </div></section>`
}

function managerBody(sessions, selected, connected) {
  const window = activeWindow(selected)
  return `<section class="tmux-section">
    <div class="tmux-section-title"><h3>会话 <small>${sessions.length}</small></h3>
      ${button('new-session', '新建会话', { image: 'plus', cls: 'primary' })}</div>
    ${sessionRows(sessions, selected)}${selected ? sessionTools(selected, connected) : ''}</section>
    ${
      window
        ? `<section class="tmux-section">
          <div class="tmux-section-title"><h3>窗口 <small>${selected.windows.length}</small></h3>
            ${button('new-window', '新建窗口', { image: 'plus' })}</div>
          ${windows(selected)}
          <div class="tmux-actions">
            ${button('rename-window', '重命名窗口', { image: 'pencil', iconOnly: true })}
            ${button('kill-window', '关闭窗口', { image: 'x', iconOnly: true })}
            <select data-tmux-op="select-layout" aria-label="排列窗格布局"${window.panes.length < 2 ? ' disabled' : ''}>
              <option value="">排列布局</option>${layouts.map(([key, label]) => `<option value="${key}">${label}</option>`).join('')}
            </select>
            ${button('synchronize-panes', '同步输入', { pressed: window.sync, disabled: window.panes.length < 2 && !window.sync })}
          </div></section>${paneTools(window)}`
        : ''
    }`
}

function showHistory(pane, result) {
  const d = modal(
    `窗格 ${pane.index} 的回滚内容`,
    `<p class="muted">最近 500 行回滚及当前屏幕${result.truncated ? '，仅显示末尾 256 KiB' : ''}</p>
      <textarea readonly rows="15" aria-label="窗格输出"></textarea><p role="status"></p>`,
    '复制内容',
    async () => {
      const status = $('p[role=status]', d)
      try {
        await writeClipboardText(result.text)
        status.textContent = '已复制'
      } catch {
        $('textarea', d).select()
        status.textContent = '请使用系统快捷键复制选中的内容'
      }
      return false
    },
  )
  d.classList.add('tmux-history')
  $('textarea', d).value = result.text
  $('.popup-actions .close', d).textContent = '关闭'
}

export function mountTmux(shell, api, terminal) {
  const toggle = $('#term-tmux', shell)
  const quick = $('.tmux-quick', shell)
  const terminalArea = $('.term-console', shell)
  const narrow = matchMedia('(max-width: 680px)')
  const aside = $('#term-tmux-manager', shell)
  aside.innerHTML = `<div class="tmux-heading">
    <h2 id="term-tmux-title">${icon('panels-top-left', 17)} tmux 管理</h2>
    <div class="tmux-actions">
      ${button('refresh', '刷新 tmux', { image: 'refresh-cw', iconOnly: true, cls: 'bare' })}
      ${button('close', '收起 tmux 管理', { image: 'x', iconOnly: true, cls: 'bare' })}
    </div></div>
    <p class="tmux-message" role="status" hidden></p><div class="tmux-body"></div>`
  const body = $('.tmux-body', aside)
  const message = $('.tmux-message', aside)
  const close = $('[data-tmux-op=close]', aside)
  const markup = new Map()
  let snapshot, selectedID, tabID, wsState, pending, quickWindow
  let error = '',
    revision = 0,
    busy = false
  const sessions = () => snapshot?.sessions || []
  const current = () => sessions().find((s) => s.id === tabID)
  const selected = () => sessions().find((s) => s.id === selectedID) || current() || sessions()[0]

  function paint(container, html) {
    if (markup.get(container) === html) return
    const focused = document.activeElement
    const restoreFocus = container.contains(focused) && focused.dataset.tmuxOp
    const windowScroll = $('.tmux-windows', container)?.scrollLeft || 0
    const sessionScroll = $('.tmux-sessions', container)?.scrollTop || 0
    markup.set(container, html)
    container.innerHTML = html
    const windowList = $('.tmux-windows', container)
    const sessionList = $('.tmux-sessions', container)
    if (windowList) windowList.scrollLeft = windowScroll
    if (sessionList) sessionList.scrollTop = sessionScroll
    if (restoreFocus) {
      const replacement = $$('[data-tmux-op]:not(:disabled)', container).find(
        (el) => el.dataset.tmuxOp === restoreFocus && el.dataset.id === focused.dataset.id,
      )
      replacement?.focus({ preventScroll: true })
    }
  }

  function render() {
    const session = current()
    const window = activeWindow(session)
    quick.hidden = !window || wsState !== 1
    const nextQuickWindow = quick.hidden ? '' : session.id + '/' + window.id
    if (nextQuickWindow) {
      paint(
        quick,
        `${windows(session)}<div class="tmux-actions">
          ${window.sync ? '<span class="tmux-sync" title="输入会发送到此窗口的多个窗格">同步输入</span>' : ''}
          ${button('new-window', '新建窗口', { image: 'plus', iconOnly: true, cls: 'bare' })}
          ${button('split-h', '左右拆分', { image: 'columns-2', iconOnly: true, cls: 'bare' })}
          ${button('split-v', '上下拆分', { image: 'rows-2', iconOnly: true, cls: 'bare' })}
        </div>`,
      )
      const chosen = nextQuickWindow !== quickWindow && $('.tmux-windows button[aria-pressed=true]', quick)
      if (chosen) {
        const bar = chosen.parentElement.getBoundingClientRect()
        const rect = chosen.getBoundingClientRect()
        if (rect.right > bar.right) chosen.parentElement.scrollLeft += rect.right - bar.right
        else if (rect.left < bar.left) chosen.parentElement.scrollLeft -= bar.left - rect.left
      }
    }
    quickWindow = nextQuickWindow
    if (aside.hidden) return
    const s = selected()
    const status =
      error ||
      (!snapshot ? '正在读取 tmux…' : !snapshot.installed ? '主机尚未安装 tmux。安装后可刷新列表。' : '')
    message.textContent = status
    message.hidden = !status
    message.classList.toggle('error', !!error)
    paint(body, snapshot?.installed ? managerBody(sessions(), s, s && terminal.connected(s.id)) : '')
  }

  function load(force = false) {
    if (pending && !force) return pending
    const request = ++revision
    pending = (async () => {
      try {
        const data = await api(endpoint)
        if (request !== revision) return
        snapshot = data
        error = ''
        selectedID = selected()?.id
        terminal.sync(sessions())
      } catch (err) {
        if (request === revision) error = err.message
      } finally {
        if (request === revision) {
          pending = null
          render()
        }
      }
    })()
    return pending
  }

  function syncOverlay() {
    terminalArea.inert = narrow.matches && !aside.hidden
  }

  function setOpen(open, restoreFocus = true) {
    aside.hidden = !open
    syncOverlay()
    toggle.setAttribute('aria-expanded', open)
    if (open) {
      close.focus()
      render()
      if (!busy) void load()
    } else if (restoreFocus) toggle.focus()
  }

  function focusTerminal() {
    if (narrow.matches && !aside.hidden) setOpen(false, false)
    terminal.focus()
  }

  async function perform(data, after) {
    if (busy) return false
    busy = true
    aside.setAttribute('aria-busy', 'true')
    try {
      const result = await api(endpoint, data)
      after?.(result)
      if (data.action !== 'capture-pane') await load(true)
      return true
    } catch (err) {
      void load(true)
      throw err
    } finally {
      busy = false
      aside.removeAttribute('aria-busy')
    }
  }

  function nameDialog(action, target, name = '', fromQuick = false) {
    const isSession = action.endsWith('-session')
    const create = action.startsWith('new-')
    const object = isSession ? '会话' : '窗口'
    let opened = false
    const d = modal(
      (create ? '新建 tmux ' : '重命名 tmux ') + object,
      `<label>${object}名称<input name="name" value="${esc(name)}" autocomplete="off" spellcheck="false"
        ${isSession ? 'required maxlength="32" pattern="[A-Za-z0-9_\\x2d]{1,32}" placeholder="例如 build"' : `maxlength="64" ${create ? 'placeholder="留空则由 tmux 命名"' : 'required'}`}>
      </label>${isSession ? '<p class="muted">使用英文字母、数字、下划线或连字符。</p>' : ''}
      <p class="tmux-form-error" role="alert"></p>`,
      action === 'new-session' ? '创建并连接' : create ? '创建' : '保存',
      async (form) => {
        const status = $('.tmux-form-error', d)
        status.textContent = ''
        const name = form.get('name').trim()
        try {
          return await perform({ ...target, action, name }, (result) => {
            if (action === 'new-session') {
              selectedID = result.id
              opened = terminal.open({ id: result.id, name })
            }
          })
        } catch (err) {
          status.textContent = err.message
          return false
        }
      },
    )
    d.addEventListener('close', () => {
      if (d.returnValue === 'ok' && (opened || fromQuick)) focusTerminal()
    })
  }

  async function handle(op, value, fromQuick) {
    if (op === 'close') return setOpen(false)
    if (busy) return
    if (op === 'refresh') return load(true)
    if (op === 'browse-session') {
      selectedID = value
      return render()
    }
    if (op === 'new-session') return nameDialog(op)
    const s = fromQuick ? current() : selected()
    if (!s) return
    const window = activeWindow(s)
    const pane = activePane(window)
    const sessionTarget = { session: s.id }
    const windowTarget = { ...sessionTarget, window: window?.id }
    const paneTarget = { ...windowTarget, pane: pane?.id }
    let data = { action: op }
    switch (op) {
      case 'attach':
        if (terminal.open(s)) focusTerminal()
        return render()
      case 'detach':
        terminal.detach(s.id)
        render()
        return load(true)
      case 'rename-session':
        return nameDialog(op, sessionTarget, s.name)
      case 'new-window':
        return nameDialog(op, sessionTarget, '', fromQuick)
      case 'rename-window':
        return nameDialog(op, windowTarget, window.name)
      case 'kill-session':
        if (
          !(await confirmAction(
            '结束 tmux 会话',
            `结束「${s.name}」会关闭会话及未被其他会话引用的窗口。`,
            '结束会话',
          ))
        )
          return
        Object.assign(data, sessionTarget)
        break
      case 'kill-window': {
        const effect = s.windows.length === 1 ? '这是会话的最后一个窗口，关闭窗口也会结束会话。' : ''
        if (!(await confirmAction('关闭 tmux 窗口', `关闭窗口「${window.name}」？${effect}`, '关闭窗口')))
          return
        Object.assign(data, windowTarget)
        break
      }
      case 'kill-pane': {
        const effect = window.panes.length === 1 ? '这是窗口的最后一个窗格，关闭窗格也会关闭此窗口。' : ''
        if (
          !(await confirmAction(
            '关闭 tmux 窗格',
            `关闭窗格 ${pane.index} 并结束其中的进程？${effect}`,
            '关闭窗格',
          ))
        )
          return
        Object.assign(data, paneTarget)
        break
      }
      case 'clear-history':
        if (!(await confirmAction('清空 tmux 回滚', `清空窗格 ${pane.index} 的回滚记录？`, '清空回滚')))
          return
        Object.assign(data, paneTarget)
        break
      case 'capture-pane':
        return perform({ ...data, ...paneTarget }, (result) => showHistory(pane, result))
      case 'mouse':
        Object.assign(data, sessionTarget, { value: s.mouse ? 'off' : 'on' })
        break
      case 'synchronize-panes':
        Object.assign(data, windowTarget, { value: window.sync ? 'off' : 'on' })
        break
      case 'select-layout':
        Object.assign(data, windowTarget, { value })
        break
      case 'select-window':
        Object.assign(data, sessionTarget, { window: value })
        break
      case 'select-pane':
        Object.assign(data, windowTarget, { pane: value })
        break
      case 'split-h':
      case 'split-v':
        data = { ...paneTarget, action: 'split-window', value: op === 'split-h' ? 'horizontal' : 'vertical' }
        break
      case 'resize-pane':
        Object.assign(data, paneTarget, { value })
        break
      case 'swap-pane':
        Object.assign(data, paneTarget, { value: 'U' })
        break
      case 'zoom-pane':
        Object.assign(data, paneTarget)
        break
      default:
        return
    }
    if ((await perform(data)) && fromQuick && s.id === tabID) terminal.focus()
  }

  function trigger(op, value, fromQuick) {
    void handle(op, value, fromQuick).catch((err) => {
      error = err.message
      render()
      toast(error, 'error')
    })
  }
  for (const region of [aside, quick]) {
    region.addEventListener('click', (e) => {
      const button = e.target.closest('button[data-tmux-op]')
      if (button) trigger(button.dataset.tmuxOp, button.dataset.id, region === quick)
    })
  }
  body.addEventListener('change', (e) => {
    const { tmuxOp } = e.target.dataset
    if (!tmuxOp || !e.target.value) return
    trigger(tmuxOp, e.target.value, false)
    if (tmuxOp === 'select-layout') e.target.value = ''
    if (tmuxOp === 'select-pane') e.target.value = activePane(activeWindow(selected()))?.id || ''
  })
  narrow.addEventListener('change', syncOverlay)
  toggle.onclick = () => setOpen(aside.hidden)
  aside.onkeydown = (e) => {
    if (e.key === 'Escape' && !e.defaultPrevented && !e.isComposing) setOpen(false)
  }
  const poll = () => {
    if (
      !document.hidden &&
      !busy &&
      (!aside.hidden || (tabID && wsState < 2)) &&
      snapshot?.installed !== false
    )
      void load()
  }
  setInterval(poll, 2500)
  document.addEventListener('visibilitychange', poll)
  return {
    terminalChanged(id, state) {
      const changed = tabID !== id || wsState !== state
      if (tabID !== id && id) selectedID = id
      tabID = id
      wsState = state
      if (!changed) return
      render()
      if (!busy && (!aside.hidden || id)) void load()
    },
  }
}
