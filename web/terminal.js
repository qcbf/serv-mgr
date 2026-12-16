import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import { icon, esc, $, $$, toast, modal, confirmAction, writeClipboardText } from './ui.js'

import { prefs, prefsKey, themes } from './terminal-options.js'
import { bindIME } from './terminal-input.js'
import { mountTmux } from './terminal-tmux.js'
import { uploadFile, downloadFile } from './terminal-transfer.js'

const tool = (id, name, i) =>
  `<button id="term-${id}" title="${name}" aria-label="${name}" class="bare">${icon(i, 16)}</button>`
const hotkeys = [
  ['Esc', '\x1b'],
  ['Tab', '\t'],
  ['Ctrl+C', '\x03'],
  ['Ctrl+D', '\x04'],
  ['Ctrl+L', '\x0c'],
  ['Ctrl+Z', '\x1a'],
  ['Home', '\x1b[H'],
  ['End', '\x1b[F'],
  ['↑', '\x1b[A'],
  ['↓', '\x1b[B'],
  ['←', '\x1b[D'],
  ['→', '\x1b[C'],
]
const encoder = new TextEncoder()
const clipboardDecoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })
function oscClipboardText(data) {
  const separator = data.indexOf(';')
  if (separator < 0 || (separator !== 0 && data.slice(0, separator) !== 'c')) return ''
  const encoded = data.slice(separator + 1)
  // Accept bounded text writes to the clipboard. OSC 52 queries carry '?'.
  if (!encoded || encoded === '?' || encoded.length > 1_048_576) return ''
  try {
    return clipboardDecoder.decode(Uint8Array.from(atob(encoded), (byte) => byte.charCodeAt(0)))
  } catch {
    return ''
  }
}
const searchStyle = {
  decorations: {
    matchBorder: '#ca9131',
    matchOverviewRuler: '#ca9131',
    activeMatchBorder: '#49a8fc',
    activeMatchColorOverviewRuler: '#49a8fc',
  },
}
export function render(root, api, session) {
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
 <button id="term-tmux" type="button" aria-expanded="false" aria-controls="term-tmux-manager" title="管理 tmux 会话">${icon('panels-top-left', 15)} tmux</button>
 <div class="term-tools">
 ${tool('draft', '编辑单行命令，插入后手动回车', 'pencil')}${tool('bottom', '回到最新输出', 'arrow-down')}
 ${tool('search', '搜索输出 (Ctrl+Shift+F)', 'search')}${tool('copy', '复制选中内容', 'copy')}${tool('paste', '粘贴', 'clipboard')}${tool('clear', '清空回滚区', 'eraser')}
 ${tool('upload', '上传文件', 'upload')}${tool('download', '下载文件', 'download')}
 ${tool('smaller', '缩小字号', 'minus')}${tool('larger', '放大字号', 'plus')}${tool('full', '切换全屏', 'maximize')}
 <a href="/terminal/settings" target="_blank" rel="noopener" title="终端设置" aria-label="终端设置">${icon('settings', 16)}</a>
 </div></div>
 <div class="term-workspace"><div class="term-console">
 <div class="tmux-quick" aria-label="tmux 窗口工具栏" hidden></div>
 <div class="term-stage"><div class="term-find" hidden><input type="search" placeholder="搜索终端输出" aria-label="搜索终端输出"><small role="status"></small>${tool('prev', '上一个', 'arrow-up')}${tool('next', '下一个', 'arrow-down')}${tool('dismiss', '关闭搜索', 'x')}</div></div>
 <form class="term-draft" hidden><input aria-label="单行命令" placeholder="先编辑，再插入终端。不会自动回车" autocomplete="off" spellcheck="false" autocapitalize="off"><button class="primary">插入</button><button type="button" class="bare" aria-label="收起输入栏">${icon('x', 16)}</button></form>
 <div class="term-keys">${hotkeys.map(([name], i) => `<button data-key="${i}">${name}</button>`).join('')}</div>
 </div><aside id="term-tmux-manager" aria-labelledby="term-tmux-title" hidden></aside></div>
 <div class="term-foot between"><div class="row"><span id="term-state"></span><button id="term-reconnect" hidden>重新连接</button></div>
 <span class="term-help">Ctrl + Shift + C 复制　 Ctrl + Shift + V 粘贴　·　${session.config.idleMinutes ? '空闲 ' + session.config.idleMinutes + ' 分钟断开' : '空闲不断开'}</span><span id="term-size"></span></div>
 <div class="term-menu" role="menu" aria-label="终端操作" hidden>
 <button type="button" class="bare" role="menuitem" data-op="copy">${icon('copy', 16)}复制</button>
 <button type="button" class="bare" role="menuitem" data-op="paste">${icon('clipboard', 16)}粘贴</button>
 <button type="button" class="bare" role="menuitem" data-op="upload">${icon('upload', 16)}上传文件</button>
 <button type="button" class="bare" role="menuitem" data-op="download">${icon('download', 16)}下载文件</button>
 <button type="button" class="bare" role="menuitem" data-op="selectAll">${icon('rows-3', 16)}全选</button>
 <button type="button" class="bare" role="menuitem" data-op="search">${icon('search', 16)}搜索输出</button>
 <button type="button" class="bare" role="menuitem" data-op="clear">${icon('eraser', 16)}清空回滚区</button>
 </div>
 </section>`
  const shell = $('.terminal-shell'),
    stage = $('.term-stage'),
    menu = $('.term-menu'),
    menuCopy = $('[data-op=copy]', menu),
    draft = $('.term-draft'),
    line = $('input', draft),
    find = $('.term-find'),
    matches = $('small', find),
    query = $('input', find)
  const transferButtons = $$('#term-upload, #term-download, [data-op=upload], [data-op=download]', shell)
  let transferPending = false
  let active,
    num = 0
  const tabs = new Set()
  function updateTransferButtons() {
    const disabled = transferPending || active?.ws?.readyState !== 1 || !active.connectionID
    for (const button of transferButtons) button.disabled = disabled
  }
  const refresh = () => {
    updateTransferButtons()
    tmux.terminalChanged(active?.tmux?.id, active?.ws?.readyState)
    if (!active) return
    const { term, state, ws } = active
    $('#term-state').textContent = state
    $('#term-state').className = ws.readyState === 1 ? 'connected' : ''
    $('#term-reconnect').hidden = ws.readyState < 2
    $('#term-size').textContent = term.cols + ' × ' + term.rows
  }
  async function transfer(t, openDialog) {
    if (transferPending || t.ws.readyState !== 1 || !t.connectionID) return
    const { ws, connectionID } = t
    transferPending = true
    updateTransferButtons()
    try {
      const { path } = await api('/api/terminal/cwd?' + new URLSearchParams({ id: connectionID }))
      if (active !== t || t.ws !== ws || ws.readyState !== 1) return
      openDialog(api, path).addEventListener(
        'close',
        () => {
          if (active === t && t.ws === ws) t.term.focus()
        },
        { once: true },
      )
    } catch (err) {
      if (active === t && t.ws === ws) toast(err.message, 'error')
    } finally {
      transferPending = false
      updateTransferButtons()
    }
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
    const text = t.term.getSelection() || t.clipboardText
    if (!text) {
      toast('请先选择终端内容', 'error')
      return
    }
    try {
      t.term.focus()
      await writeClipboardText(text)
      toast('已复制')
    } catch {
      toast('浏览器未能写入剪贴板', 'error')
    }
  }
  function pasteText(t, text) {
    if (!text || t !== active || t.ws.readyState !== 1) return
    t.resetIME()
    t.clipboardText = ''
    t.term.paste(text)
  }
  async function pasteFromClipboard(t) {
    const { ws } = t
    if (ws.readyState !== 1) return
    try {
      t.term.focus()
      const text = await navigator.clipboard.readText()
      if (t.ws === ws) pasteText(t, text)
    } catch {
      toast('无法读取剪贴板，请用浏览器快捷键粘贴（Ctrl + Shift + V 或 ⌘ + V）', 'error')
    }
  }
  function hideMenu(restoreFocus = false) {
    if (menu.hidden) return
    menu.hidden = true
    if (restoreFocus) active?.term.focus()
  }
  function showMenu(x, y) {
    menuCopy.disabled = !active.term.hasSelection() && !active.clipboardText
    $('[data-op=paste]', menu).disabled = active.ws.readyState !== 1
    menu.hidden = false
    menu.style.left = Math.max(6, Math.min(x, innerWidth - menu.offsetWidth - 6)) + 'px'
    menu.style.top = Math.max(6, Math.min(y, innerHeight - menu.offsetHeight - 6)) + 'px'
    $('button:not(:disabled)', menu).focus({ preventScroll: true })
  }
  function search() {
    find.hidden = false
    query.focus()
    query.select()
    lookup()
  }
  function lookup() {
    if (!query.value) {
      active.search.clearDecorations()
      matches.textContent = ''
    } else active.search.findNext(query.value, { ...searchStyle, incremental: true })
  }
  function select(t) {
    hideMenu()
    if (!find.hidden && active && tabs.has(active)) active.search.clearDecorations()
    active = t
    draft.hidden = !t.editing
    line.value = t.draft || ''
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
    const params = new URLSearchParams({ cols: term.cols, rows: term.rows, cwd: '1' })
    if (t.tmux) params.set('tmuxSession', t.tmux.id)
    url.search = params
    const ws = (t.ws = new WebSocket(url, ['servmgr', 'csrf.' + session.csrf]))
    ws.binaryType = 'arraybuffer'
    t.connectionID = ''
    t.state = '正在连接…'
    refresh()
    ws.onopen = () => {
      t.state = '已连接 · ' + session.hostname
      ws.send(JSON.stringify({ cols: term.cols, rows: term.rows }))
      refresh()
    }
    ws.onmessage = ({ data }) => {
      if (t.ws !== ws || !tabs.has(t)) return
      if (typeof data === 'string') {
        t.connectionID = JSON.parse(data).id
        updateTransferButtons()
      } else term.write(new Uint8Array(data))
    }
    ws.onclose = (e) => {
      if (!tabs.has(t) || t.ws !== ws) return
      const hint =
        e.code === 1006
          ? '连接意外中断，请检查登录状态、网络和反向代理的 WebSocket 设置。'
          : '请检查会话有效期和连接上限。'
      t.state = e.reason || `连接已关闭（${e.code}）`
      term.writeln(`\r\n\x1b[90m[连接已关闭 · ${e.code}] ${e.reason || hint}\x1b[0m`)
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
    removeTab(t)
  }
  function removeTab(t) {
    if (!tabs.has(t)) return
    tabs.delete(t)
    t.ws.close()
    t.term.dispose()
    t.node.remove()
    t.label.remove()
    if (active === t) {
      hideMenu()
      if (tabs.size) select([...tabs].at(-1))
      else {
        active = null
        draft.hidden = true
        line.value = ''
        $('#term-state').textContent = '点击 + 打开终端'
        $('#term-state').className = ''
        $('#term-reconnect').hidden = true
        $('#term-size').textContent = ''
        find.hidden = true
      }
    }
    refresh()
  }
  function add(tmux = null) {
    if (
      session.config.terminalLimit > 0 &&
      [...tabs].filter((t) => t.ws.readyState < 2).length >= session.config.terminalLimit
    ) {
      toast('已达到同时连接上限', 'error')
      return false
    }
    const term = new Terminal({
      theme: themes[p.theme],
      fontFamily: 'Consolas, Menlo, "Liberation Mono", monospace',
      fontSize: p.font,
      lineHeight: 1.18,
      scrollback: p.scrollback,
      cursorBlink: p.blink,
      macOptionClickForcesSelection: true,
      // The search addon's match decorations use xterm's registerDecoration.
      allowProposedApi: true,
    })
    const t = {
      term,
      tmux,
      modifyOtherKeys: false,
      clipboardText: '',
      fit: new FitAddon(),
      search: new SearchAddon(),
      node: document.createElement('div'),
      label: document.createElement('div'),
    }
    term.loadAddon(t.fit)
    term.loadAddon(t.search)
    t.search.onDidChangeResults(({ resultCount, resultIndex }) => {
      if (active === t && !find.hidden)
        matches.textContent = !query.value
          ? ''
          : !resultCount
            ? '未找到'
            : resultIndex < 0
              ? '超过上限'
              : resultIndex + 1 + ' / ' + resultCount
    })
    tabs.add(t)
    t.label.className = 'term-label'
    t.label.innerHTML = `<button class="bare">${icon('terminal', 15)}<span>${tmux ? 'tmux · ' + esc(tmux.name) : '本机 ' + ++num}</span></button><button class="bare" aria-label="关闭此终端">${icon('x', 14)}</button>`
    t.label.firstChild.onclick = () => select(t)
    t.label.firstChild.title = '双击重命名标签'
    t.label.firstChild.ondblclick = () => {
      const label = t.label.firstChild.lastChild
      modal(
        '重命名终端标签',
        `<label>标签名称<input name="title" required maxlength="30" value="${esc(label.textContent)}"></label>`,
        '重命名',
        (f) => {
          const title = f.get('title').trim()
          if (!title) return false
          t.customTitle = true
          label.textContent = title
          t.term.focus()
        },
      )
    }
    t.label.lastChild.onclick = () => close(t)
    $('#term-tabs').append(t.label)
    t.node.className = 'term-node'
    stage.append(t.node)
    term.open(t.node)
    t.resetIME = bindIME(term, t.node)
    term.parser.registerOscHandler(52, (data) => {
      if (t !== active) return true
      const text = oscClipboardText(data)
      if (!text) return true
      t.clipboardText = text
      if (!menu.hidden) menuCopy.disabled = false
      if (!document.hasFocus() || document.activeElement !== term.textarea) return true
      // PTY output can arrive after the browser's user activation has expired.
      // Keep the text available to explicit copy actions when the write is blocked.
      const copyHint = () => {
        if (t === active && t.clipboardText === text) toast('请在终端右键菜单中选择「复制」')
      }
      if (navigator.userActivation?.isActive) writeClipboardText(text).catch(copyHint)
      else copyHint()
      return true
    })
    // Pi requests xterm's modifyOtherKeys level 2 to distinguish Shift+Enter.
    term.parser.registerCsiHandler({ prefix: '>', final: 'm' }, ([option, level]) => {
      if (option !== 4) return false
      t.modifyOtherKeys = level === 2
      return true
    })
    term.parser.registerEscHandler({ final: 'c' }, () => {
      t.modifyOtherKeys = false
      t.clipboardText = ''
      return false
    })
    term.onData((data) => send(t, data))
    term.onResize((size) => {
      if (t.ws?.readyState === 1) t.ws.send(JSON.stringify(size))
      if (active?.ws) refresh()
    })
    term.attachCustomKeyEventHandler((e) => {
      if (e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')) {
        if (e.type === 'keydown') {
          e.preventDefault()
          const { left, bottom } = term.textarea.getBoundingClientRect()
          showMenu(left, bottom)
        }
        return false
      }
      if (t.modifyOtherKeys && e.key === 'Enter' && e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey) {
        if (e.type === 'keydown') {
          e.preventDefault()
          t.clipboardText = ''
          term.input('\x1b[27;2;13~')
        }
        return false
      }
      if (e.ctrlKey && e.shiftKey) {
        // Leave the native paste shortcut to the browser, including on HTTP.
        if (e.code === 'KeyV') return false
        const action = { KeyC: () => copy(t), KeyF: search }[e.code]
        if (action) {
          if (e.type === 'keydown') {
            e.preventDefault()
            action()
          }
          return false
        }
      }
      if (e.type === 'keydown' && !['Control', 'Shift', 'Alt', 'Meta'].includes(e.key)) t.clipboardText = ''
      return true
    })
    select(t)
    connect(t)
    t.label.scrollIntoView({ inline: 'nearest', block: 'nearest' })
    return true
  }
  function scale(diff) {
    p.font = Math.max(1, p.font + diff)
    try {
      localStorage.setItem(prefsKey, JSON.stringify(p))
    } catch {}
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
    draft: (t) => {
      t.editing = !t.editing
      draft.hidden = !t.editing
      if (t.editing) line.focus()
      else t.term.focus()
    },
    bottom: (t) => {
      t.term.scrollToBottom()
      t.term.focus()
    },
    copy,
    paste: pasteFromClipboard,
    upload: (t) => transfer(t, uploadFile),
    download: (t) => transfer(t, downloadFile),
    selectAll: (t) => t.term.selectAll(),
    clear: (t) => {
      t.clipboardText = ''
      t.term.clear()
      t.term.focus()
    },
    search,
    prev: (t) => t.search.findPrevious(query.value, searchStyle),
    next: (t) => t.search.findNext(query.value, searchStyle),
    smaller: () => scale(-1),
    larger: () => scale(1),
    dismiss: (t) => {
      find.hidden = true
      t.search.clearDecorations()
      t.term.focus()
    },
    reconnect: (t) => {
      t.modifyOtherKeys = false
      t.clipboardText = ''
      // Queue the reset after any output from the previous connection.
      t.term.write('\x1bc')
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
  }
  const tabFor = (id) => [...tabs].find((t) => t.tmux?.id === id)
  const tmux = mountTmux(shell, api, {
    open(session) {
      const t = tabFor(session.id)
      if (!t) return add(session)
      select(t)
      if (t.ws.readyState >= 2) actions.reconnect(t)
      return true
    },
    detach(id) {
      const t = tabFor(id)
      if (t) removeTab(t)
    },
    connected(id) {
      return (tabFor(id)?.ws.readyState ?? 3) < 2
    },
    sync(sessions) {
      for (const t of tabs) {
        if (!t.tmux) continue
        const session = sessions.find((s) => s.id === t.tmux.id)
        if (!session || session.name === t.tmux.name) continue
        t.tmux = session
        if (!t.customTitle) t.label.firstChild.lastChild.textContent = 'tmux · ' + session.name
      }
    },
    focus: () => active?.term.focus(),
  })
  for (const [id, fn] of Object.entries(actions))
    $('#term-' + id)?.addEventListener('click', () => {
      if (active || id === 'add' || id === 'full') fn(active)
    })
  stage.addEventListener(
    'mousedown',
    (e) => {
      if (!active?.node.contains(e.target)) return
      if (e.button === 0) active.clipboardText = ''
      // Reserve the secondary button for the menu even when the TUI tracks the mouse.
      if (e.button === 2) e.stopPropagation()
    },
    true,
  )
  stage.addEventListener(
    'paste',
    (e) => {
      if (!active?.node.contains(e.target)) return
      // Consume the native event once. xterm 6 forwards the text but leaves
      // the browser free to insert it again into the IME's hidden textarea.
      e.preventDefault()
      e.stopPropagation()
      pasteText(active, e.clipboardData?.getData('text/plain'))
    },
    true,
  )
  stage.addEventListener(
    'contextmenu',
    (e) => {
      if (!active?.node.contains(e.target)) return
      e.preventDefault()
      e.stopPropagation()
      showMenu(e.clientX, e.clientY)
    },
    true,
  )
  menu.onclick = (e) => {
    const op = e.target.closest('button')?.dataset.op
    if (!op || !active) return
    hideMenu(true)
    actions[op](active)
  }
  menu.onkeydown = (e) => {
    if (e.key === 'Escape' || e.key === 'Tab') {
      if (e.key === 'Escape') e.preventDefault()
      hideMenu(true)
      return
    }
    if (!['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(e.key)) return
    e.preventDefault()
    const items = $$('button:not(:disabled)', menu)
    const index = items.indexOf(document.activeElement)
    if (e.key === 'Home') items[0].focus()
    else if (e.key === 'End') items.at(-1).focus()
    else items[(index + items.length + (e.key === 'ArrowDown' ? 1 : -1)) % items.length].focus()
  }
  menu.onfocusout = (e) => {
    if (!menu.contains(e.relatedTarget)) hideMenu()
  }
  document.addEventListener(
    'pointerdown',
    (e) => {
      if (!menu.contains(e.target)) hideMenu()
    },
    true,
  )
  window.addEventListener('resize', () => hideMenu(true))
  query.oninput = (e) => {
    if (!e.isComposing) lookup()
  }
  query.oncompositionend = lookup
  query.onkeydown = (e) => {
    if (e.isComposing || e.keyCode === 229) return
    if (e.key === 'Escape') actions.dismiss(active)
    if (e.key === 'Enter') actions[e.shiftKey ? 'prev' : 'next'](active)
  }
  line.oninput = () => {
    active.draft = line.value
  }
  line.onkeydown = (e) => {
    if (e.key === 'Escape' && !e.isComposing && e.keyCode !== 229) actions.draft(active)
  }
  $('button.bare', draft).onclick = () => actions.draft(active)
  draft.onsubmit = (e) => {
    e.preventDefault()
    if (!active || active.ws.readyState !== 1) return toast('终端尚未连接', 'error')
    if (!line.value) return
    if (/[\x00-\x1f\x7f]/.test(line.value)) return toast('命令中包含控制字符', 'error')
    if (encoder.encode(line.value).length + active.ws.bufferedAmount > 1048564)
      return toast('输入量过大，请分批插入', 'error')
    pasteText(active, line.value)
    line.value = active.draft = ''
    actions.draft(active)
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
