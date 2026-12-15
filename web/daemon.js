import { $, $$, icon, esc, confirmAction, toast } from './ui.js'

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
    '将关闭当前面板和所有 Web 终端，再通过 systemd 启动。保存的端口和监听设置会生效，需要重新登录。',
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

async function reconnect(root) {
  root.innerHTML = `<section class="card pad stack"><h2>等待 systemd 启动面板</h2><p role="status">正在恢复连接。启动后需要重新登录。</p>
 <p>若更改过面板端口或监听地址，请使用新地址访问。</p><div><a class="btn" href="/settings/daemon">重新连接</a></div></section>`
  for (let i = 0; i < 35; i++) {
    await new Promise((resolve) => setTimeout(resolve, 1000))
    try {
      const response = await fetch('/api/session', { cache: 'no-store', signal: AbortSignal.timeout(2500) })
      if (response.ok && (await response.json()).authenticated === false) {
        location.replace('/settings/daemon')
        return
      }
    } catch {
      /* The listener is briefly unavailable during handoff. */
    }
  }
  $('[role=status]', root).textContent =
    '暂时无法连接。请通过 SSH 检查 systemctl status serv-mgr.service 和面板监听地址。'
}

export async function renderDaemon(root, api) {
  root.innerHTML = '<div class="stack daemon-page"></div>'
  const panel = $('.daemon-page', root)
  async function load(action) {
    const el = $$('button', panel)
    el.forEach((b) => (b.disabled = true))
    try {
      const s = await api('/api/daemon', action ? { action, confirm: true } : undefined)
      if (s.switching) {
        await reconnect(panel)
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
