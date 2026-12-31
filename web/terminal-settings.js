import { $, icon, toast, confirmAction, esc } from './ui.js'
import { prefs, prefsKey, themes } from './terminal-options.js'

export function render(root, api, session) {
  const p = prefs()
  const cfg = session.config
  root.innerHTML = `<form class="card stack settings-card">
    <div class="between"><h2>${icon('terminal')}终端设置</h2><a class="btn" href="/terminal/shell">打开终端 ${icon('chevron-right', 14)}</a></div>
    <div><h3>连接</h3><p>对这台服务器生效。连接数或空闲时间填 0 表示不限。</p></div>
    <div class="formgrid">
      <label>Web 终端<select name="terminal"><option value="true">启用</option><option value="false">停用</option></select></label>
      <label>同时连接数<input type="number" min="0" name="terminalLimit" value="${cfg.terminalLimit}" required></label>
      <label>空闲断开（分钟）<input type="number" min="0" name="idleMinutes" value="${cfg.idleMinutes}" required></label>
    </div>
    <hr>
    <div><h3>外观与回滚</h3><p>仅保存在当前浏览器。保存后已打开的终端会同步更新外观。</p></div>
    <div class="formgrid">
      <label>配色<select name="theme"><option value="paper">青竹宣纸</option><option value="night">石墨灰</option><option value="black">黑色</option><option value="light">浅色</option></select></label>
      <label>字号（像素）<input type="number" min="1" name="font" value="${p.font}" required></label>
      <label>光标<select name="blink"><option value="">常亮</option><option value="1">闪烁</option></select></label>
      <label>回滚行数<input type="number" min="0" name="scrollback" value="${p.scrollback}" required></label>
    </div>
    <pre class="terminal-preview" aria-label="终端外观预览"><b>${esc(session.hostname)}</b> ~ $ <span>ls</span>
<span>data/</span>  serv-mgr  README.md
<b>${esc(session.hostname)}</b> ~ $ <i></i></pre>
    <div class="row actions"><button class="primary">${icon('save', 16)} 保存设置</button><span class="muted" role="status"></span></div>
  </form>`
  const form = $('form', root),
    f = form.elements,
    preview = $('.terminal-preview', root)
  f.terminal.value = String(cfg.terminal)
  f.theme.value = p.theme
  f.blink.value = p.blink ? '1' : ''
  function updatePreview() {
    const t = themes[f.theme.value]
    preview.style.background = t.background
    preview.style.color = t.foreground
    preview.style.fontSize = (f.font.valueAsNumber || p.font) + 'px'
    preview.style.setProperty('--prompt', t.green || '#94e0c2')
    preview.style.setProperty('--cmd', t.blue || t.cursor)
    preview.classList.toggle('blinking', !!f.blink.value)
  }
  form.oninput = updatePreview
  updatePreview()
  form.onsubmit = async (event) => {
    event.preventDefault()
    const btn = $('button.primary', root),
      state = $('[role=status]', form)
    btn.disabled = true
    state.textContent = ''
    try {
      const terminal = f.terminal.value === 'true'
      if (
        !terminal &&
        cfg.terminal &&
        !(await confirmAction('停用 Web 终端', '这会断开所有打开的面板终端。', '停用'))
      )
        return
      const changes = {
        terminal,
        terminalLimit: f.terminalLimit.valueAsNumber,
        idleMinutes: f.idleMinutes.valueAsNumber,
      }
      if (Object.keys(changes).some((k) => changes[k] !== cfg[k])) {
        Object.assign(cfg, await api('/api/settings', changes))
      }
      localStorage.setItem(
        prefsKey,
        JSON.stringify({
          theme: f.theme.value,
          font: f.font.valueAsNumber,
          blink: !!f.blink.value,
          scrollback: f.scrollback.valueAsNumber,
        }),
      )
      state.textContent = '已保存'
    } catch (err) {
      toast(err.message, 'error')
    } finally {
      btn.disabled = false
    }
  }
}
