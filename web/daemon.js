import { $, $$, icon, esc, bytes, confirmAction, toast } from './ui.js'
import { request } from './request.js'

const actions = {
  upgrade: [
    '改为 2 秒重启',
    '仅更新异常退出后的等待时间，当前面板和开机启动状态不受影响。',
    'timer',
    'primary',
  ],
  install: [
    '添加守护',
    '创建 serv-mgr.service 并开启开机启动。当前面板继续运行，添加后可单独选择立即接管。',
    'plus',
    'primary',
  ],
  enable: ['开启自启', '下次开机时由 systemd 启动此面板。当前进程不受影响。', 'power', ''],
  disable: ['关闭自启', '下次开机不再自动启动。当前服务的异常重启策略保持不变。', 'power', ''],
  takeover: [
    '立即接管',
    '将通过 systemd 重新启动面板，Web 终端会断开，保存的端口和监听设置会生效。',
    'play',
    'primary',
  ],
  remove: [
    '移除守护',
    '将关闭开机启动并移除 serv-mgr.service。当前进程继续运行，退出后需手动启动。程序、数据库和站点文件都会保留。',
    'trash-2',
    'danger',
  ],
}

function buttons(s) {
  if (s.issue || !s.available) return ''
  const keys = s.installed
    ? [
        ...(s.legacy ? ['upgrade'] : []),
        ...(s.active ? [] : ['takeover']),
        s.enabled ? 'disable' : 'enable',
        'remove',
      ]
    : ['install']
  return keys
    .map((k) => {
      const [label, , ico, cls] = actions[k]
      return `<button class="${cls}" data-action="${k}">${icon(ico, 14)}${label}</button>`
    })
    .join('')
}
function stateText(s) {
  if (!s.available) return '不可用'
  if (!s.installed) return '未添加'
  if (s.active) return s.current ? '运行中' : '其他实例运行中'
  return (
    { inactive: '未启动', failed: '启动失败', activating: '启动中', deactivating: '停止中' }[s.state] ||
    s.state
  )
}
function description(s) {
  if (!s.available) return '当前面板可以继续运行。'
  if (s.issue) return '只能查看当前状态。'
  if (!s.installed)
    return s.current
      ? '服务文件已移除，本次运行会持续到面板退出。'
      : '添加后可立即将面板交由 systemd 运行，也可以等到下次开机。'
  if (!s.current) return '当前面板由手动启动，立即接管会短暂中断连接。'
  return '当前进程由 systemd 管理。关闭开机启动不会停止正在运行的面板。'
}
function view(s) {
  const managed = s.current && s.installed
  const paths = [
    ['程序路径', s.executable],
    ['数据目录', s.dataDir],
    ['服务文件', s.path],
    ['面板 PID', s.pid],
  ]
  const facts = [
    ['当前运行方式', managed ? 'systemd' : s.current ? '原服务进程' : '独立进程', managed],
    ['服务状态', stateText(s), managed],
    ['开机启动', s.installed ? (s.enabled ? '已开启' : '已关闭') : '—', s.enabled],
    ['异常重启', !s.issue && s.available ? (s.legacy ? '5 秒后重启' : '2 秒后重启') : '—', false],
  ]
  return `<section class="card pad stack">
 <div class="between daemon-head"><h2>${icon('shield-check', 17)}面板守护</h2><button id="daemon-refresh">${icon('refresh-cw', 14)}刷新状态</button></div>
 <div class="daemon-facts">${facts.map(([k, v, ok]) => `<div><span>${k}</span><b class="${ok ? 'running' : ''}">${esc(v)}</b></div>`).join('')}</div>
 ${s.issue ? `<div class="notice">${esc(s.issue)}</div>` : ''}
 <p>${description(s)}</p>
 ${!s.issue && s.available ? `<div class="row daemon-actions">${buttons(s)}</div>` : ''}
 </section>
 <div class="daemon-grid">
 <section class="card pad stack">
 <h3>实例信息</h3><dl class="daemon-files">${paths.map(([k, v]) => `<dt>${k}</dt><dd>${esc(v || '—')}</dd>`).join('')}</dl>
 <p>服务直接运行这里的程序，沿用当前数据目录与显式指定的监听参数。请保留程序和数据目录的位置。</p>
 ${s.available ? `<h3>服务日志</h3><pre>journalctl -u serv-mgr.service -n 80</pre>` : ''}
 </section>
 ${s.preview && !s.issue ? `<section class="card pad stack"><h3>${s.installed ? '服务配置' : '待添加的服务配置'}</h3><pre>${esc(s.preview)}</pre></section>` : ''}
 </div>`
}

async function reconnect(root, instance, updating = false) {
  const title = updating ? '程序已替换，正在等待面板重启' : '等待 systemd 启动面板'
  root.innerHTML = `<section class="card pad stack"><h2>${title}</h2><p role="status">正在恢复连接。</p>
 <p>若更改过面板端口或监听地址，请使用新地址访问。</p><div><a class="btn" href="${esc(location.pathname)}">重新连接</a></div></section>`
  const status = $('[role=status]', root)
  let lastError
  for (let i = 0; i < 35; i++) {
    await new Promise((resolve) => setTimeout(resolve, 1000))
    try {
      const session = await request('/api/session', { signal: AbortSignal.timeout(2500) })
      if (typeof session?.authenticated === 'boolean' && session.instance !== instance) {
        location.reload()
        return
      }
      lastError = '还在等待面板重启。'
    } catch (err) {
      lastError = err.message
    }
    status.textContent = `正在重连（${i + 1}/35）　${lastError}`
  }
  status.className = 'error'
  status.textContent =
    lastError +
    (updating
      ? '暂时无法连接。请检查 systemd 服务或 Docker 容器的重启策略和日志。未配置自动重启时，请手动启动面板。'
      : '暂时无法连接。请通过 SSH 检查 systemctl status serv-mgr.service 和面板监听地址。')
}

export async function renderUpdate(root, api) {
  const info = await api('/api/update')
  const limit = bytes(info.maxBytes)
  root.innerHTML = `<section class="card stack settings-card update-page">
 <div class="row actions"><h2>${icon('refresh-cw', 16)}当前版本</h2><strong id="current-version">${esc(info.version)}</strong><span class="muted">${esc(info.platform)}</span></div>
 <p>程序路径　<code>${esc(info.executable)}</code></p>
 <hr>
 <div><h2>${icon('upload', 16)}本地更新</h2>
 <p>请选择来源可信、与当前平台匹配的 ZIP 包（最大 ${limit}）。更新仅替换面板程序，保留数据和配置。</p></div>
 <div class="notice">${info.supported ? '请先确认 systemd 或 Docker 已开启自动重启。更新期间 Web 终端会断开。' : '本地更新仅支持 Linux。'}</div>
 <div class="row actions" ${info.supported ? '' : 'hidden'}>
 <input type="file" hidden accept=".zip,application/zip" id="update-file">
 <button id="update-pick">${icon('folder', 15)}选择 ZIP 包</button>
 <span id="update-name" class="muted">未选择文件</span>
 <button class="primary" disabled>${icon('upload', 15)}上传并更新</button></div>
 <span role="status" class="muted" hidden></span></section>`
  if (!info.supported) return
  const input = $('#update-file', root)
  const pick = $('#update-pick', root)
  const submit = $('button.primary', root)
  const status = $('[role=status]', root)
  function message(text, error = false) {
    status.textContent = text
    status.hidden = !text
    status.className = error ? 'error' : 'muted'
  }
  pick.onclick = () => input.click()
  input.onchange = () => {
    const file = input.files[0]
    $('#update-name', root).textContent = file ? `${file.name}（${bytes(file.size)}）` : '未选择文件'
    submit.disabled = true
    message('')
    if (!file) return
    if (!/\.zip$/i.test(file.name) || !file.size) return message('请选择有效的 ZIP 文件。', true)
    if (file.size > info.maxBytes) return message(`更新包不能超过 ${limit}。`, true)
    submit.disabled = false
  }
  submit.onclick = async () => {
    const file = input.files[0]
    if (!file || submit.disabled) return
    pick.disabled = submit.disabled = true
    message(`正在上传并校验 ${file.name}（${bytes(file.size)}），请勿关闭页面…`)
    try {
      const { instance } = await api('/api/session')
      const result = await api('/api/update?confirm=1', file)
      if (!result?.restarting) throw Error('未收到重启确认，请刷新页面检查版本后再决定是否重试。')
      await reconnect(root, instance, true)
    } catch (err) {
      const hint =
        err.status === 413
          ? `当前 ZIP 为 ${bytes(file.size)}。可在面板站点设置 client_max_body_size 32m; 并重载 Nginx，或直连面板上传。`
          : err.uncertain
            ? '更新结果未知，请重新连接并核对版本，避免重复上传。'
            : ''
      message(err.message + ' ' + hint, true)
      pick.disabled = submit.disabled = false
    }
  }
}

export async function renderDaemon(root, api) {
  root.innerHTML = '<div class="stack daemon-page"></div>'
  const panel = $('.daemon-page', root)
  async function load(action) {
    const el = $$('button', panel)
    el.forEach((b) => (b.disabled = true))
    try {
      const instance = action === 'takeover' ? (await api('/api/session')).instance : undefined
      const s = await api('/api/daemon', action ? { action, confirm: true } : undefined)
      if (s.switching) {
        await reconnect(panel, instance)
        return
      }
      panel.innerHTML = view(s)
      if (action) toast('守护设置已更新')
      $('#daemon-refresh', panel).onclick = () => load()
      for (const btn of $$('[data-action]', panel))
        btn.onclick = async () => {
          const key = btn.dataset.action
          const [label, msg] = actions[key]
          if (await confirmAction(label, msg, '确认' + label)) await load(key)
        }
    } catch (err) {
      el.forEach((b) => (b.disabled = false))
      if (!el.length) throw err
      toast(err.message, 'error')
    }
  }
  await load()
}
