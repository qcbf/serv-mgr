import { esc, icon, $, $$, toast, confirmAction } from './ui.js'
const header = (ico, title, desc) => `<div><h2>${icon(ico)}${title}</h2><p>${desc}</p></div>`
const field = (name, label, value, attr, hint = '') =>
  `<label>${label}<input name="${name}" value="${esc(value)}" required ${attr}>${hint ? `<small>${hint}</small>` : ''}</label>`
const number = (cfg, key, label, min, max, hint = '') =>
  field(
    key,
    label,
    cfg[key],
    `type="number" min="${min}" ${max == null ? '' : `max="${max}"`} step="${key === 'quotaGiB' ? 'any' : 1}"`,
    hint,
  )
const select = (key, label, val, opts) =>
  `<label>${label}<select name="${key}">${Object.entries(opts)
    .map(([v, n]) => `<option value="${esc(v)}" ${v === String(val) ? 'selected' : ''}>${esc(n)}</option>`)
    .join('')}</select></label>`
const grid = (fields) => `<div class="formgrid">${fields.join('')}</div>`

async function renderWebDAV(root, api) {
  let info = await api('/api/webdav')
  if (!Array.isArray(info.users) || !info.users.length) {
    info.users = [
      {
        id: 0,
        username: info.username || '',
        path: info.path || '',
        passwordSet: Boolean(info.passwordSet),
      },
    ]
  }
  const render = () => {
    const users = info.users
      .map(
        (user, index) => `<div class="card stack" data-webdav-user="${user.id}">
          <div class="between"><h3>${icon('user-round', 16)}账户 ${index + 1}</h3>${user.id ? `<button type="button" class="danger" data-delete>${icon('trash-2', 16)}删除</button>` : ''}</div>
          <div class="formgrid">
            <label>账号<input name="username" value="${esc(user.username)}" required maxlength="128"></label>
            <label>共享目录<input name="path" value="${esc(user.path)}" required></label>
            <label>密码<input name="password" type="password" autocomplete="new-password" placeholder="${user.passwordSet ? '••••••••' : ''}"><small>${user.passwordSet ? '留空会沿用当前密码。' : '新增账户时必须填写密码。'}</small></label>
          </div>
          <div class="row actions"><button class="primary" type="button" data-save>${icon('save', 16)}保存账户</button><span class="muted" role="status"></span></div>
        </div>`,
      )
      .join('')
    root.innerHTML = `<div class="stack">
      <form class="card stack settings-card" data-webdav-global>
        <div><h2>${icon('folder')}WebDAV 文件挂载</h2>
          <p>可以为不同账户设置独立密码和共享目录。WebDAV 密码与面板登录密码相互独立。</p>
        </div>
        <hr>
        <label class="check"><input type="checkbox" name="enabled" ${info.enabled ? 'checked' : ''}>启用 WebDAV</label>
        <div class="formgrid">
          <label>WebDAV 监听地址<input name="listen" value="${esc(info.listen)}" required placeholder="127.0.0.1:1111/webdav"><small>填写后端完整本地地址，默认绑定 127.0.0.1。修改后需要重启 ServMgr。</small></label>
        </div>
        <div class="row actions"><button class="primary" type="submit">${icon('save', 16)}保存 WebDAV 设置</button><span class="muted" role="status"></span></div>
        <p>所有账户都使用 <code>${esc(info.url || '/webdav/')}</code> 挂载地址。每个账户只能看到自己配置的目录。程序会在目录不存在时创建，支持浏览、下载、上传、新建目录、重命名、删除和文件锁。</p>
        ${info.passwordFile ? `<div class="notice">首个账户的随机密码保存在 <code>${esc(info.passwordFile)}</code>。建议登录后为该账户设置自己的密码。</div>` : ''}
        <div class="notice"><b>挂载提示</b><br>后端监听地址用于 Nginx 转发。公网挂载地址由你的 Nginx 域名决定，例如 <code>https://dav.example.com/webdav/</code>。请优先使用 HTTPS 地址。Windows 选择“此电脑 → 添加一个网络位置”，macOS 选择 Finder“前往 → 连接服务器”，填写公网挂载地址和对应账户的 WebDAV 密码。通过反向代理时，请保留 WebDAV 方法和请求体转发。</div>
      </form>
      <div class="between"><h2>${icon('user-round')}WebDAV 账户</h2><button type="button" data-add>${icon('plus', 16)}新增账户</button></div>
      <div class="stack" data-webdav-users>${users}</div>
    </div>`
    const form = $('[data-webdav-global]', root)
    form.onsubmit = async (event) => {
      event.preventDefault()
      const button = $('button.primary', form)
      const state = $('[role=status]', form)
      const listen = form.elements.listen.value.trim()
      const enabled = form.elements.enabled.checked
      if (
        (listen !== info.listen || enabled !== info.enabled) &&
        !(await confirmAction('更改 WebDAV 服务', '监听地址或启用状态发生变化，是否继续？', '确认保存'))
      )
        return
      button.disabled = true
      state.textContent = ''
      try {
        info = await api('/api/webdav', { enabled, listen })
        toast('WebDAV 设置已保存')
        render()
      } catch (err) {
        toast(err.message, 'error')
      } finally {
        button.disabled = false
      }
    }
    $('[data-add]', root).onclick = () => {
      if (info.users.some((user) => !user.id)) return
      info.users.push({ id: 0, username: '', path: '', passwordSet: false })
      render()
      $('[data-webdav-user="0"] input[name="username"]', root)?.focus()
    }
    $$('[data-webdav-user]', root).forEach((card) => {
      const id = Number(card.dataset.webdavUser)
      $('[data-save]', card).onclick = async () => {
        const button = $('[data-save]', card)
        const state = $('[role=status]', card)
        button.disabled = true
        state.textContent = ''
        try {
          info = await api('/api/webdav/users', {
            id,
            username: $('input[name="username"]', card).value.trim(),
            path: $('input[name="path"]', card).value.trim(),
            password: $('input[name="password"]', card).value,
          })
          toast(id ? 'WebDAV 账户已保存' : 'WebDAV 账户已新增')
          render()
        } catch (err) {
          toast(err.message, 'error')
        } finally {
          button.disabled = false
        }
      }
      $('[data-delete]', card)?.addEventListener('click', async () => {
        const username = $('input[name="username"]', card).value.trim()
        if (
          !(await confirmAction(
            '删除 WebDAV 账户',
            `账户 ${username || id} 将无法继续挂载，是否删除？`,
            '确认删除',
          ))
        )
          return
        const button = $('[data-delete]', card)
        button.disabled = true
        try {
          try {
            info = await api('/api/webdav/users', { action: 'delete', id })
          } catch (err) {
            if (err.status !== 409) throw err
            const removePath = await confirmAction(
              '删除共享目录',
              `账户 ${username || id} 的共享目录中还有内容，是否同时删除目录及其中的所有文件？选择保留会删除账户并保留目录。`,
              '删除目录',
            )
            info = await api('/api/webdav/users', { action: 'delete', id, deletePath: removePath })
          }
          toast(info.pathRemoved ? 'WebDAV 账户和共享目录已删除' : 'WebDAV 账户已删除，共享目录已保留')
          render()
        } catch (err) {
          toast(err.message, 'error')
          button.disabled = false
        }
      })
    })
  }
  render()
}

export async function render(root, tab, api, session, menus) {
  if (tab === 'daemon') return (await import('./daemon.js')).renderDaemon(root, api)
  if (tab === 'update') return (await import('./daemon.js')).renderUpdate(root, api)
  if (tab === 'webdav') return renderWebDAV(root, api)
  let cfg = session.config,
    body = ''
  if (tab === 'general') {
    const homes = Object.fromEntries(
      Object.entries(menus).flatMap(([section, [label, , pages]]) =>
        Object.entries(pages).map(([tab, title]) => ['/' + section + '/' + tab, label + ' / ' + title]),
      ),
    )
    body =
      header('settings', '面板设置', '更改名称和默认访问页面后，刷新页面即可看到效果。') +
      grid([field('name', '面板显示名称', cfg.name, ''), select('home', '默认访问页面', cfg.home, homes)]) +
      '<hr>' +
      header('user-round', '登录与会话', '填 0 表示不限。修改有效期后，当前会话会立即更新。') +
      grid([number(cfg, 'hours', '登录有效期（小时）', 0), number(cfg, 'sessionLimit', '同时登录数', 0)]) +
      '<hr>' +
      header(
        'shield',
        '面板登录防护',
        '从首次失败开始计时，窗口内达到次数即封禁该 IP。登录成功清零。封禁只影响面板密码验证，已登录会话仍可用。',
      ) +
      grid([
        number(cfg, 'loginAttempts', '失败次数', 0, null, '填 0 关闭防护并清除封禁。'),
        number(cfg, 'loginWindowMinutes', '统计窗口（分钟）', 1),
        number(cfg, 'loginBanMinutes', '封禁时长（分钟）', 1),
      ]) +
      `<div class="formgrid"><label class="full">可信反向代理 IP（可选）
      <input name="trustedProxy" value="${esc(cfg.trustedProxy)}" maxlength="45" placeholder="留空直接使用连接来源 IP">
      <small>仅当该代理会覆盖 X-Real-IP 时填写它的直连 IP。同机 Nginx 通常为 127.0.0.1。未配置时，经过同一代理的用户共用失败计数。</small></label></div>
      <div class="between"><p data-client></p><button type="button" data-refresh-bans>刷新封禁列表</button></div>
      <div data-bans></div><hr>` +
      header(
        'globe',
        '访问地址',
        '当前监听 ' + esc(session.address) + '。监听地址和端口在服务重启后生效，启动参数优先。',
      ) +
      grid([
        `<label>监听范围<select id="bind-mode">
         <option value="0.0.0.0">全部 IPv4 地址</option>
         <option value="127.0.0.1">仅本机（Nginx 反向代理）</option>
         <option value="custom">指定 IP</option>
        </select></label>`,
        field('bind', '监听 IP', cfg.bind, 'maxlength="45"'),
        number(cfg, 'port', '面板端口', 1, 65535),
      ]) +
      '<p id="bind-hint" hidden></p>'
  } else if (tab === 'security') {
    body =
      header('key-round', '修改登录密码', '保存后所有面板会话将退出，已连接的终端也会断开。') +
      grid([
        field('current', '当前密码', '', 'type="password" autocomplete="current-password"'),
        field('password', '新密码', '', 'type="password" autocomplete="new-password"'),
        field('repeat', '确认新密码', '', 'type="password" autocomplete="new-password"'),
      ])
  } else {
    const [m, now] = await Promise.all([api('/api/monitor/settings'), api('/api/monitor/now')])
    cfg = m
    const interfaces = [...new Set([...(now.interfaces || []), m.interface].filter(Boolean))]
    body =
      header('activity', '监控与进程快照', '每 5 秒采样一次。快照间隔或阈值填 0 可关闭对应的记录。') +
      grid([
        number(m, 'retentionDays', '历史保留天数', 0, null, '0 表示一直保留。'),
        number(m, 'snapshotMinutes', '常规快照间隔（分钟）', 0),
        number(m, 'cpuThreshold', 'CPU 使用率阈值（%）', 0, 100),
        number(m, 'memoryThreshold', '内存使用率阈值（%）', 0, 100),
        number(m, 'ioThreshold', '磁盘读写合计阈值（MiB/s）', 0),
      ]) +
      '<hr>' +
      header(
        'arrow-up-down',
        '流量统计',
        '按上下行流量总和计费，达到额度时将在概览提醒。更换网卡只影响新采样。',
      ) +
      grid([
        select('interface', '统计网卡', m.interface, {
          '': '自动排除常见虚拟网卡',
          ...Object.fromEntries(interfaces.map((n) => [n, n])),
        }),
        number(m, 'resetDay', '每月重置日期', 1, 31),
        number(m, 'quotaGiB', '月流量额度（GiB）', 0, null, '0 表示不限制。'),
      ])
  }
  root.innerHTML = `<form class="card stack settings-card">
 ${body}<hr><div class="row actions"><button class="primary">${icon('save', 16)} 保存设置</button><span class="muted" role="status"></span></div></form>`
  const form = $('form', root)
  async function bans() {
    const list = $('[data-bans]', form)
    const refresh = $('[data-refresh-bans]', form)
    refresh.disabled = true
    try {
      const { current, items } = await api('/api/login-bans')
      $('[data-client]', form).textContent = '当前来源 ' + current + '　已封禁 ' + items.length + ' 个 IP'
      list.innerHTML = items
        .map(
          ({ ip, count, until }, i) => `<div class="between login-ban">
        <code>${esc(ip)}</code><p>失败 ${count} 次 · ${new Date(until).toLocaleString('zh-CN', { hour12: false })} 解封</p>
        <button type="button" data-unban="${i}">解除封禁</button></div>`,
        )
        .join('')
      list.hidden = !items.length
      list.onclick = async (event) => {
        const button = event.target.closest('[data-unban]')
        if (!button) return
        const { ip, until } = items[button.dataset.unban]
        if (!(await confirmAction('解除封禁', '允许 ' + ip + ' 再次尝试登录面板？', '解封'))) return
        button.disabled = true
        try {
          await api('/api/login-bans', { ip, until })
          toast('已解除封禁')
        } catch (err) {
          toast(err.message, 'error')
        }
        await bans()
      }
    } catch (err) {
      list.hidden = false
      list.textContent = err.message
    } finally {
      refresh.disabled = false
    }
  }
  if (tab === 'general') {
    $('[data-refresh-bans]', form).onclick = bans
    bans()
    const mode = $('#bind-mode', form),
      bind = form.elements.bind,
      port = form.elements.port
    function hint() {
      const target = $('#bind-hint', form)
      target.hidden = bind.value !== '127.0.0.1'
      target.textContent = target.hidden ? '' : 'Nginx 代理目标 http://127.0.0.1:' + (port.value || '端口')
    }
    function sync() {
      mode.value = ['0.0.0.0', '127.0.0.1'].includes(bind.value) ? bind.value : 'custom'
      hint()
    }
    bind.oninput = sync
    port.oninput = hint
    mode.onchange = () => {
      if (mode.value === 'custom') {
        bind.focus()
        bind.select()
        return
      }
      bind.value = mode.value
      hint()
    }
    sync()
  }
  form.onsubmit = async (e) => {
    e.preventDefault()
    const btn = $('button.primary', root),
      state = $('[role=status]', form)
    btn.disabled = true
    state.textContent = ''
    try {
      const data = Object.fromEntries(new FormData(form))
      if (tab === 'security') {
        if (data.password !== data.repeat) throw Error('两次输入的新密码不一致')
        await api('/api/password', { current: data.current, password: data.password })
        location.replace('/')
        return
      }
      const change = {}
      for (const [k, v] of Object.entries(data)) {
        change[k] = typeof cfg[k] === 'number' ? Number(v) : typeof cfg[k] === 'boolean' ? v === 'true' : v
      }
      if (
        tab === 'general' &&
        change.loginAttempts === 0 &&
        cfg.loginAttempts > 0 &&
        !(await confirmAction(
          '关闭登录防护',
          '将立即解除所有面板登录封禁，并停止限制密码尝试次数。',
          '确认关闭',
        ))
      )
        return
      if (
        ((change.bind && change.bind !== cfg.bind) || (change.port && change.port !== cfg.port)) &&
        !(await confirmAction(
          '更改面板地址',
          change.bind === '127.0.0.1' ? '重启后只能从本机直接访问面板。' : '重启后请通过新的监听地址连接。',
          '确认更改',
        ))
      )
        return
      if (
        change.retentionDays > 0 &&
        (!cfg.retentionDays || change.retentionDays < cfg.retentionDays) &&
        !(await confirmAction('缩短保留期限', '超过新期限的历史记录将被删除。', '继续'))
      )
        return
      const monitor = tab === 'monitor'
      const changedAddress = tab === 'general' && (change.port !== cfg.port || change.bind !== cfg.bind)
      cfg = await api(monitor ? '/api/monitor/settings' : '/api/settings', change)
      state.textContent = changedAddress ? '已保存，监听地址和端口在重启服务后生效。' : '已保存'
      if (tab === 'general') {
        $('.brand b').textContent = cfg.name
        await bans()
      }
      toast('设置已保存')
    } catch (err) {
      toast(err.message, 'error')
    } finally {
      btn.disabled = false
    }
  }
}
