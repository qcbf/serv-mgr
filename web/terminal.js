import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import { icon, esc, $, $$, toast, modal, confirmAction } from './ui.js'

import { prefs, prefsKey, themes } from './terminal-options.js'

const tool = (id, name, i) =>
  `<button id="term-${id}" title="${name}" aria-label="${name}" class="bare">${icon(i, 16)}</button>`
const hotkeys = [
  ['Esc', '\x1b'],
  ['Tab', '\t'],
  ['Ctrl+C', '\x03'],
  ['Ctrl+D', '\x04'],
  ['Ctrl+L', '\x0c'],
  ['↑', '\x1b[A'],
  ['↓', '\x1b[B'],
  ['←', '\x1b[D'],
  ['→', '\x1b[C'],
]
const encoder = new TextEncoder()
export function render(root, session) {
  const p = prefs()
  if (!session.config.terminal || session.platform !== 'linux') {
    root.innerHTML = `<div class="card pad">${session.platform !== 'linux' ? 'Web 终端仅支持 Linux。' : 'Web 终端已停用。'} <a href="/terminal/settings">终端设置</a></div>`
    return
  }
  root.classList.add('has-terminal')
  root.innerHTML = `<section class="terminal-shell card" style="--canvas:${themes[p.theme].background}">
 <div class="term-toolbar">
 <div id="term-tabs"></div>
 ${tool('add', '新建终端', 'plus')}
 <button id="term-tmux" title="使用已安装的 tmux，退出浏览器后保留会话">tmux</button>
 <div class="term-tools">
 ${tool('search', '搜索输出 (Ctrl+Shift+F)', 'search')}${tool('copy', '复制选中内容', 'copy')}${tool('paste', '粘贴', 'clipboard')}${tool('clear', '清空回滚区', 'eraser')}
 ${tool('smaller', '缩小字号', 'minus')}${tool('larger', '放大字号', 'plus')}${tool('full', '切换全屏', 'maximize')}
 <a href="/terminal/settings" target="_blank" rel="noopener" title="终端设置" aria-label="终端设置">${icon('settings', 16)}</a>
 </div></div>
 <div class="term-stage"><div class="term-find" hidden><input type="search" placeholder="搜索终端输出" aria-label="搜索终端输出">${tool('prev', '上一个', 'arrow-up')}${tool('next', '下一个', 'arrow-down')}${tool('dismiss', '关闭搜索', 'x')}</div></div>
 <div class="term-keys">${hotkeys.map(([name], i) => `<button data-key="${i}">${name}</button>`).join('')}</div>
 <div class="term-foot between"><div class="row"><span id="term-state"></span><button id="term-reconnect" hidden>重新连接</button></div>
 <span class="term-help">Ctrl + Shift + C 复制　 Ctrl + Shift + V 粘贴　·　${session.config.idleMinutes ? '空闲 ' + session.config.idleMinutes + ' 分钟断开' : '空闲不断开'}</span><span id="term-size"></span></div>
 </section>`
  const shell = $('.terminal-shell'),
    stage = $('.term-stage'),
    find = $('.term-find'),
    query = $('input', find)
  let active,
    num = 0
  const tabs = new Set()
  const refresh = () => {
    if (!active) return
    const { term, state, ws } = active
    $('#term-state').textContent = state
    $('#term-state').className = ws.readyState === 1 ? 'connected' : ''
    $('#term-reconnect').hidden = ws.readyState < 2
    $('#term-size').textContent = term.cols + ' × ' + term.rows
  }
  function send(t, str) {
    if (t.ws?.readyState !== 1) return
    const buf = encoder.encode(str)
    if (buf.length + t.ws.bufferedAmount > 1048576) {
      toast('输入量过大，请分批粘贴', 'error')
      return
    }
    for (let i = 0; i < buf.length; i += 16384) t.ws.send(buf.subarray(i, i + 16384))
  }
  async function copy(t) {
    if (!t.term.hasSelection()) {
      toast('请先选择终端内容', 'error')
      return
    }
    try {
      await navigator.clipboard.writeText(t.term.getSelection())
      toast('已复制')
    } catch {
      toast('请用 HTTPS 或浏览器复制快捷键', 'error')
    }
  }
  async function paste(t) {
    try {
      t.term.paste(await navigator.clipboard.readText())
      t.term.focus()
    } catch {
      toast('无法读取剪贴板，请使用 Ctrl + V', 'error')
    }
  }
  function search() {
    find.hidden = false
    query.focus()
    query.select()
  }
  function select(t) {
    active = t
    for (const other of tabs) {
      other.node.hidden = t !== other
      other.label.classList.toggle('chosen', t === other)
    }
    find.hidden = true
    t.fit.fit()
    t.term.focus()
    if (t.ws) refresh()
  }
  function connect(t) {
    const { term } = t
    const url = new URL('/api/terminal', location.href)
    url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
    url.search = new URLSearchParams({ cols: term.cols, rows: term.rows, tmux: t.tmux })
    const ws = (t.ws = new WebSocket(url, ['servmgr', 'csrf.' + session.csrf]))
    ws.binaryType = 'arraybuffer'
    t.state = '正在连接…'
    refresh()
    ws.onopen = () => {
      t.state = '已连接 · ' + session.hostname
      ws.send(JSON.stringify({ cols: term.cols, rows: term.rows }))
      refresh()
    }
    ws.onmessage = (e) => term.write(new Uint8Array(e.data))
    ws.onclose = (e) => {
      if (!tabs.has(t) || t.ws !== ws) return
      t.state = e.reason || '连接已关闭'
      term.writeln('\r\n\x1b[90m[连接已关闭] ' + (e.reason || '请检查会话有效期和连接上限。') + '\x1b[0m')
      refresh()
    }
  }
  async function close(t) {
    if (
      t.ws.readyState < 2 &&
      !(await confirmAction(
        '关闭终端',
        t.tmux ? 'tmux 会话将保留在主机上。' : '关闭连接会结束当前 Shell，未保存的工作可能丢失。',
        '关闭',
      ))
    )
      return
    tabs.delete(t)
    t.ws.close()
    t.term.dispose()
    t.node.remove()
    t.label.remove()
    if (active === t) {
      if (tabs.size) select([...tabs].at(-1))
      else {
        active = null
        $('#term-state').textContent = '点击 + 打开终端'
        $('#term-state').className = ''
        $('#term-reconnect').hidden = true
        $('#term-size').textContent = ''
        find.hidden = true
      }
    }
  }
  function add(tmux = '') {
    if (
      session.config.terminalLimit > 0 &&
      [...tabs].filter((t) => t.ws.readyState < 2).length >= session.config.terminalLimit
    ) {
      toast('已达到同时连接上限', 'error')
      return
    }
    const term = new Terminal({
      theme: themes[p.theme],
      fontFamily: 'Consolas, Menlo, "Liberation Mono", monospace',
      fontSize: p.font,
      lineHeight: 1.18,
      scrollback: p.scrollback,
      cursorBlink: p.blink,
      allowProposedApi: false,
    })
    const t = {
      term,
      tmux,
      fit: new FitAddon(),
      search: new SearchAddon(),
      node: document.createElement('div'),
      label: document.createElement('div'),
    }
    term.loadAddon(t.fit)
    term.loadAddon(t.search)
    tabs.add(t)
    t.label.className = 'term-label'
    t.label.innerHTML = `<button class="bare">${icon('terminal', 15)}${tmux ? 'tmux · ' + esc(tmux) : '本机 ' + ++num}</button><button class="bare" aria-label="关闭此终端">${icon('x', 14)}</button>`
    t.label.firstChild.onclick = () => select(t)
    t.label.lastChild.onclick = () => close(t)
    $('#term-tabs').append(t.label)
    t.node.className = 'term-node'
    stage.append(t.node)
    term.open(t.node)
    term.onData((data) => send(t, data))
    term.onResize((size) => {
      if (t.ws?.readyState === 1) t.ws.send(JSON.stringify(size))
      if (active?.ws) refresh()
    })
    term.attachCustomKeyEventHandler((e) => {
      if (!(e.ctrlKey && e.shiftKey)) return true
      const action = { KeyC: () => copy(t), KeyV: () => paste(t), KeyF: search }[e.code]
      if (!action) return true
      if (e.type === 'keydown') {
        e.preventDefault()
        action()
      }
      return false
    })
    select(t)
    connect(t)
    t.label.scrollIntoView({ inline: 'nearest', block: 'nearest' })
  }
  function scale(diff) {
    p.font = Math.max(1, p.font + diff)
    for (const t of tabs) t.term.options.fontSize = p.font
    active?.fit.fit()
  }
  window.addEventListener('storage', (e) => {
    if (e.key !== prefsKey) return
    Object.assign(p, prefs())
    shell.style.setProperty('--canvas', themes[p.theme].background)
    for (const { term } of tabs) {
      term.options.theme = themes[p.theme]
      term.options.fontSize = p.font
      term.options.cursorBlink = p.blink
      term.options.scrollback = p.scrollback
    }
    active?.fit.fit()
  })
  const actions = {
    add: () => add(),
    copy,
    paste,
    clear: (t) => {
      t.term.clear()
      t.term.focus()
    },
    search,
    prev: (t) => t.search.findPrevious(query.value),
    next: (t) => t.search.findNext(query.value),
    smaller: () => scale(-1),
    larger: () => scale(1),
    dismiss: (t) => {
      find.hidden = true
      t.term.focus()
    },
    reconnect: (t) => {
      t.term.reset()
      connect(t)
      t.term.focus()
    },
    full: async () => {
      try {
        if (document.fullscreenElement) await document.exitFullscreen()
        else await shell.requestFullscreen()
      } catch {
        shell.classList.toggle('enlarged')
      }
    },
    tmux: () =>
      modal(
        '打开持久会话',
        '<label>tmux 会话名<input required name="id" pattern="[A-Za-z0-9_\\x2d]{1,32}" maxlength="32" placeholder="例如 build"></label><p class="muted">需要服务器已安装 tmux。再次输入相同名称可恢复会话，执行 exit 结束会话。</p>',
        '连接',
        (f) => add(f.get('id')),
      ),
  }
  for (const [id, fn] of Object.entries(actions))
    $('#term-' + id).onclick = () => {
      if (active || ['add', 'tmux', 'full'].includes(id)) fn(active)
    }
  query.onkeydown = (e) => {
    if (e.key === 'Escape') actions.dismiss(active)
    if (e.key === 'Enter') actions[e.shiftKey ? 'prev' : 'next'](active)
  }
  $$('.term-keys button').forEach(
    (b) =>
      (b.onclick = () => {
        if (active) {
          send(active, hotkeys[b.dataset.key][1])
          active.term.focus()
        }
      }),
  )
  new ResizeObserver(() => active?.fit.fit()).observe(stage)
  window.addEventListener('beforeunload', (e) => {
    if ([...tabs].some((t) => !t.tmux && t.ws.readyState === 1)) {
      e.preventDefault()
      e.returnValue = true
    }
  })
  window.addEventListener('pagehide', () => {
    for (const t of tabs) t.ws.close()
  })
  add()
}
