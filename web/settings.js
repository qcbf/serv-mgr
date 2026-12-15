import { esc, icon, $, toast, confirmAction } from './ui.js'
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
export async function render(root, tab, api, session, menus) {
  if (tab === 'daemon') return (await import('./daemon.js')).renderDaemon(root, api)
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
      grid([
        number(cfg, 'hours', '登录有效期（小时）', 0),
        number(cfg, 'sessionLimit', '同时登录数', 0),
        number(cfg, 'loginAttempts', '每个 IP 每分钟允许失败次数', 0),
      ]) +
      '<hr>' +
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
  if (tab === 'general') {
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
      if (tab === 'general') $('.brand b').textContent = cfg.name
      toast('设置已保存')
    } catch (err) {
      toast(err.message, 'error')
    } finally {
      btn.disabled = false
    }
  }
}
