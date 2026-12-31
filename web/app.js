import { icon, esc, $, toast, reveal, confirmAction } from './ui.js'
import { request } from './request.js'

const menus = {
  overview: ['概览', 'layout-dashboard', { status: '服务器状态', traffic: '流量统计', pressure: '内存压力' }],
  docker: ['容器', 'box', { containers: '容器', images: '镜像', volumes: '存储卷', networks: '网络' }],
  terminal: ['终端', 'square-terminal', { shell: '本机终端', settings: '终端设置' }],
  sites: ['网站', 'globe', { list: '网站列表', certificates: '证书', logs: '日志' }],
  system: [
    '系统',
    'server',
    {
      host: '主机与账户',
      network: '网络',
      files: '文件',
      ssh: 'SSH 登录',
      fail2ban: '登录防护',
      swap: '交换空间',
      cleanup: '清理',
    },
  ],
  settings: [
    '设置',
    'settings',
    {
      general: '面板设置',
      daemon: '面板守护',
      monitor: '监控与流量',
      security: '登录密码',
      webdav: 'WebDAV 文件',
      update: '更新',
    },
  ],
}
const app = $('#app')
let session
async function api(path, data, decode) {
  const headers = {}
  const opts = { headers }
  if (data !== undefined) {
    opts.method = 'POST'
    if (session?.csrf) headers['X-CSRF-Token'] = session.csrf
    if (data instanceof Blob) opts.body = data
    else {
      headers['Content-Type'] = 'application/json'
      opts.body = JSON.stringify(data)
    }
  }
  try {
    return await request(path, opts, decode)
  } catch (err) {
    if (err.sessionExpired && session?.authenticated) location.reload()
    throw err
  }
}

function login() {
  app.innerHTML = `<div class="login"><div class="card">
 <div class="brand"><img src="/assets/mark.svg" alt=""><b>${esc(session.name)}</b></div>
 <h1>登录管理面板</h1><form class="stack">
 <label>面板密码<div class="pass"><input type="password" autocomplete="current-password" required name="password" autofocus placeholder="输入登录密码"><button type="button" class="bare" aria-label="显示或隐藏密码">${icon('eye')}</button></div></label>
 <div class="error" role="alert" hidden></div>
 <button class="primary">登录 ${icon('arrow-right')}</button></form>
 <details><summary>首次登录或忘记密码</summary><p>首次启动时，随机密码会显示在终端，也可在数据目录的 <code>initial-password</code> 文件中查看。忘记自设密码时，请先停止服务，使用相同数据目录运行 <code>serv-mgr -reset-password</code>。</p></details>
 </div></div>`
  reveal($('.pass button'), $('.pass input'))
  $('form').onsubmit = async (e) => {
    e.preventDefault()
    const btn = $('.primary'),
      err = $('.error')
    btn.disabled = true
    err.hidden = true
    try {
      const r = await api('/api/login', { password: $('.pass input').value })
      location.replace(location.pathname === '/' ? r.home : location.pathname + location.search)
    } catch (ex) {
      err.hidden = false
      err.textContent = ex.message
      btn.disabled = false
    }
  }
}

async function boot() {
  session = await api('/api/session')
  document.title = session.name
  if (!session.authenticated) {
    login()
    return
  }
  if (location.pathname === '/') {
    location.replace(session.config.home)
    return
  }
  const [, section, tab, extra] = location.pathname.split('/')
  if (!Object.hasOwn(menus, section) || extra !== undefined || !Object.hasOwn(menus[section][2], tab)) {
    location.replace('/overview/status')
    return
  }
  const active = (val) => (val ? ' aria-current="page"' : '')
  document.title = menus[section][2][tab] + ' · ' + session.name
  app.innerHTML = `<header><div class="top"><div class="wrap">
 <a class="brand" href="${session.config.home}"><img alt="" src="/assets/mark.svg"><b>${esc(session.name)}</b></a>
 <nav aria-label="主菜单">${Object.entries(menus)
   .map(
     ([key, [name, i, sub]]) =>
       `<a href="/${key}/${Object.keys(sub)[0]}"${active(key === section)}>${icon(i, 16)}${name}</a>`,
   )
   .join('')}</nav>
 <div class="account">${session.initial && tab !== 'security' ? '<a href="/settings/security" class="initial-alert">' + icon('shield', 14) + '修改初始密码</a>' : ''}<span title="${esc(session.hostname)}">${esc(session.hostname)}</span>
 <button id="logout" class="bare" aria-label="退出登录" title="退出登录">${icon('log-out')}</button></div></div></div>
 <div class="sub"><nav class="wrap" aria-label="子菜单">${Object.entries(menus[section][2])
   .map(([key, name]) => `<a href="/${section}/${key}"${active(key === tab)}>${name}</a>`)
   .join('')}</nav></div></header>
 <main class="wrap"><div class="loader">正在读取…</div></main>`
  $('#logout').onclick = async () => {
    if (!(await confirmAction('退出登录', '这会关闭本次登录建立的终端连接。', '退出登录'))) return
    try {
      await api('/api/logout', {})
      location.replace('/')
    } catch (e) {
      toast(e.message, 'error')
    }
  }
  for (const item of document.querySelectorAll('nav [aria-current]'))
    item.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  const root = $('main')
  if (section === 'overview') return (await import('./overview.js')).render(root, tab, api)
  if (section === 'terminal') {
    if (tab === 'settings') return (await import('./terminal-settings.js')).render(root, api, session)
    return (await import('./terminal.js')).render(root, api, session)
  }
  if (section === 'system') return (await import('./system.js')).renderSystem(root, tab, api)
  if (section === 'settings') return (await import('./settings.js')).render(root, tab, api, session, menus)
  if (section === 'sites' && tab === 'certificates')
    return (await import('./certificates.js')).renderCertificates(root, api)
  return (await import('./services.js')).renderServices(root, section, tab, api)
}
window.addEventListener('pageshow', (e) => {
  if (e.persisted) location.reload()
})
boot().catch((err) => {
  const el = $('main') || app
  el.innerHTML = `<div class="loader error">${esc(err.message)} <button>重试</button></div>`
  $('button', el).onclick = () => location.reload()
})
