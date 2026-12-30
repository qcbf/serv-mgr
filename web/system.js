import { icon, toast, confirmAction } from './ui.js'
import { uploadSystemFile } from './file-upload.js'
import {
  html,
  action,
  status,
  head,
  card,
  field,
  submit,
  note,
  selectOptions,
  copyText,
} from './system-ui.js'
import { ssh, bindSSH, keyDialog, keyDownload, sshOperation } from './system-ssh.js'
import { editorTools } from './text-editor.js'

const sections = {
  host: ['主机与账户', 'server', '主机信息、时区、校时和 Linux 账户密码'],
  network: ['网络', 'network', '网卡地址、DNS 服务器和 Hosts 配置'],
  files: ['文件', 'folder', '目录浏览、文本编辑和文件传输'],
  ssh: ['SSH 登录', 'terminal', '登录方式、授权密钥和连接保活'],
  fail2ban: ['登录防护 · Fail2ban', 'shield', '登录保护、封禁统计和 IP 解封'],
  swap: ['交换空间 · Swap', 'hard-drive', '交换设备和开机挂载'],
  cleanup: ['清理', 'eraser', '深度扫描和定时清理'],
}
const page = (p, q = '', n = 1) =>
  '/system/files?' + new URLSearchParams({ path: p, ...(q && { q }), ...(n > 1 && { page: n }) })
const at = (dir, name) => (dir === '/' ? '' : dir) + '/' + name
const dirLink = (p, text) => `<a href="${html(page(p))}">${html(text)}</a>`
const readable = (n) => {
  let i = 0
  while (n >= 1024 && i < 5) {
    n /= 1024
    i++
  }
  return `${Number(n.toFixed(i ? 1 : 0))} ${['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'][i]}`
}
const table = (
  cols,
  rows,
  empty,
) => `<div class="sys-scroll"><table><thead><tr>${cols.map((k) => `<th>${k}</th>`).join('')}</tr></thead>
  <tbody>${rows.length ? rows.join('') : `<tr><td class="sys-empty" colspan="${cols.length}">${empty}</td></tr>`}</tbody></table></div>`
const metrics = (items) =>
  `<div class="sys-metrics">${items.map(([k, v]) => `<div><span>${k}</span><strong>${v}</strong></div>`).join('')}</div>`

function host(d, query) {
  const info = card(
    head('server', '主机信息', status(d.root, 'root 权限', '普通用户')),
    metrics([
      ['操作系统', html(d.os || 'Linux')],
      ['内核版本', html(d.kernel || '—')],
      ['处理器', `${html(d.arch)} · ${d.cores} 核`],
      ['主机名', html(d.hostname)],
    ]),
  )
  const name = card(
    head('server', '主机名'),
    `
    <form data-cmd="hostname" class="sys-inline">
      ${field('系统主机名', `<input required name="value" autocomplete="off" value="${html(d.hostname)}" maxlength="64">`)}
      ${d.canHostname ? submit('保存') : ''}
    </form>
    ${note(d.canHostname ? '修改后请检查 <a href="/system/network">Hosts 配置</a> 中是否仍有旧主机名。' : '当前主机没有安装 hostnamectl。')}`,
  )
  const pw = card(
    head('key-round', '系统登录密码', '<a id="sys-user-keys" href="/system/ssh">管理 SSH 密钥</a>'),
    d.canPassword && d.users.length
      ? `
    <form data-cmd="password" id="password" class="sys-form" method="post">
      ${field('Linux 账户', `<select name="name">${selectOptions(d.users, query.get('user'))}</select>`)}
      <div class="sys-pair">
      ${field('新密码', '<input type="password" required autocomplete="new-password" name="value" placeholder="输入或随机生成">')}
      ${field('确认新密码', '<input type="password" required autocomplete="new-password" name="repeat" placeholder="再次输入新密码">')}
      </div>
      <div class="sys-tools">${submit('修改密码', true)}${action('random', '随机生成')}${action('show-password', icon('eye', 16) + '显示')}${action('copy-password', icon('copy', 15) + '复制')}</div>
    </form>${note('仅修改系统账户。<a href="/settings/security">修改面板登录密码</a>')}`
      : note('未发现可修改的本地登录账户或 chpasswd 命令。'),
  )
  const time = card(
    head('clock', '服务器时间', status(d.synchronized, '已同步', '未同步')),
    `
    <div class="sys-clock"><time>${html(d.time.replace('T', ' '))}</time><span>UTC${html(d.offset)}</span></div>
    ${
      d.timedated
        ? `
    <form data-cmd="timezone" class="sys-inline">
      ${field('系统时区', `<input name="value" required list="sys-zones" value="${html(d.timezone)}" autocomplete="off"><datalist id="sys-zones">${selectOptions(d.zones)}</datalist>`)}
      ${submit('应用时区')}
    </form>
    <div class="sys-tools">${['Asia/Shanghai', 'UTC', Intl.DateTimeFormat().resolvedOptions().timeZone]
      .filter((tz, i, a) => d.zones.includes(tz) && a.indexOf(tz) === i)
      .map((tz) => action('zone', html(tz), 'sys-link', `data-zone="${html(tz)}"`))
      .join('')}</div>
    <div class="sys-line"><div><strong>NTP 自动校时</strong> ${status(d.ntp, '已开启', '已关闭')}</div>
      ${d.canNTP ? action('ntp', d.ntp ? '关闭' : '开启') : '<span class="muted">无可用服务</span>'}
    </div>
    ${
      d.ntp
        ? note('手动设置时间前，请先关闭自动校时。')
        : `<form data-cmd="clock" class="sys-inline">
      ${field('校准为服务器当地时间', `<input type="datetime-local" name="value" value="${html(d.time)}" step="1" required>`)}
      ${submit('设置时间')}
    </form>`
    }`
        : note(`系统时区 ${html(d.timezone || '未知')}。当前环境无法使用 timedatectl。`)
    }`,
  )
  return `${info}<div class="sys-grid"><div class="stack">${name}${pw}</div>${time}</div>`
}

function network(d) {
  const nics = card(
    head('network', '网络接口'),
    table(
      ['接口', '状态', 'IP 地址', 'MAC 地址', 'MTU'],
      d.interfaces.map(
        (i) => `<tr><td><b>${html(i.name)}</b></td>
    <td>${status(i.up, '已启用', '已停用')}</td>
    <td class="sys-mono">${i.ips.map(html).join('<br>') || '—'}</td>
    <td class="sys-mono">${html(i.mac || '—')}</td><td>${i.mtu}</td></tr>`,
      ),
      '未发现网络接口',
    ),
  )
  const dns = card(
    head('network', 'DNS 服务器'),
    `
    ${d.editable ? '' : `${note('DNS 由系统管理，面板将保留原来的 resolv.conf。')}<pre>${html(d.resolved || d.dns.join('\n') || '未读取到 DNS 地址')}</pre>`}
    ${
      d.editable || d.resolved
        ? `<form class="sys-form" data-cmd="${d.editable ? 'dns' : 'resolved'}">
      ${d.editable ? '' : field('临时覆盖的网卡', `<select name="name" required>${selectOptions(d.interfaces.filter((i) => !i.loopback).map((i) => i.name))}</select>`)}
      ${field('DNS 地址', `<textarea name="value" required rows="4" spellcheck="false" placeholder="每行一个 IPv4 或 IPv6 地址">${d.editable ? html(d.dns.join('\n')) : ''}</textarea>`)}
      <div class="sys-tools">快速填入 ${['阿里云', '腾讯云', 'Cloudflare', 'Google'].map((label, i) => action('dns-preset', label, 'sys-link', `data-i="${i}"`)).join('')}</div>
      <div class="sys-tools">${submit(d.editable ? '保存 DNS' : '应用临时 DNS', true)}<button type="reset">还原输入</button></div>
    </form>${note(d.editable ? '每行填写一个 IP。部分解析器只使用前三个地址。' : '通过 resolvectl 设置，仅影响所选网卡。重连或重启后可能失效。')}`
        : note('请在终端使用网络管理工具调整解析设置。')
    }`,
  )
  const hosts = card(
    head('file-text', 'Hosts 文件'),
    d.canHosts
      ? `
    <form class="sys-form" data-cmd="hosts">
      ${field('/etc/hosts', `<textarea name="value" required rows="12" spellcheck="false" wrap="off">\n${html(d.hosts)}</textarea>`)}
      <div>${submit('保存 Hosts')}</div>
    </form>${note('每行写入一个 IP 地址及对应的主机名，使用空格分隔。')}`
      : note('当前用户不能读取 /etc/hosts 或文件过大。'),
  )
  return `${nics}<div class="sys-grid">${dns}${hosts}</div>`
}

function files(d, query) {
  const dir = d.path,
    q = query.get('q') || '',
    up = dir.slice(0, dir.lastIndexOf('/')) || '/'
  const parts = dir.split('/').filter(Boolean)
  const crumbs = [
    dirLink('/', '根目录'),
    ...parts.map((v, i) => dirLink('/' + parts.slice(0, i + 1).join('/'), v)),
  ]
  const controls = `<div class="sys-tools">
    <label>新文件权限 <select id="sys-mode"><option value="600">私有 600</option><option value="644" ${query.get('mode') === '644' ? 'selected' : ''}>网页可读 644</option></select></label>
    ${action('mkdir', icon('plus', 15) + '新建目录')}${action('create-text', icon('file-text', 15) + '新建文件')}
    ${action('pick', icon('upload', 15) + '上传', 'primary')}<input type="file" hidden id="sys-upload">
  </div>`
  const rows = d.entries.map((e, i) => {
    const dir = e.kind === 'dir',
      file = e.kind === 'file',
      p = at(d.path, e.name)
    const label = dir
      ? dirLink(p, e.name)
      : file && e.size <= 131072
        ? action('edit', html(e.name), 'sys-link', `data-i="${i}"`)
        : html(e.name)
    const download = file
      ? `<a href="/api/system/download?path=${encodeURIComponent(p)}" download="${html(e.name)}" class="sys-link">${icon('download', 14)}下载</a>`
      : ''
    const del =
      (dir || file) && !e.protected
        ? action('rename', '重命名', 'sys-link', `data-i="${i}"`) +
          action('chmod', '权限', 'sys-link', `data-i="${i}"`) +
          action('remove', icon('trash-2', 14) + '删除', 'sys-link danger', `data-i="${i}"`)
        : ''
    const edit =
      file && e.size <= 131072
        ? action('edit', icon('pencil', 14) + (e.protected ? '查看' : '编辑'), 'sys-link', `data-i="${i}"`)
        : ''
    return `<tr><td><div class="sys-entry ${dir ? 'sys-dir' : ''}">${icon(dir ? 'folder' : 'file-text', 16)}${label}</div></td>
      <td>${dir ? '目录' : file ? readable(e.size) : e.kind === 'link' ? '符号链接' : '特殊文件'}</td>
      <td class="sys-mono" title="${html(e.mode)}">${html(e.perm)}</td><td class="sys-mono">${html(e.owner)}</td>
      <td>${new Date(e.modified * 1000).toLocaleString('zh-CN', { hour12: false })}</td>
      <td><div class="sys-actions">${edit}${download}${del}</div></td></tr>`
  })
  return card(
    head('folder', '文件管理', controls),
    `
    <div class="sys-files">
      <form action="/system/files" class="sys-inline">
        <a class="btn" href="${html(page(up))}" aria-label="上级目录">${icon('arrow-up', 16)}</a>
        <input name="path" value="${html(dir)}" required aria-label="目录路径">${submit('前往')}
      </form>
      <form action="/system/files" class="sys-inline">
        <input type="hidden" name="path" value="${html(dir)}">
        <input type="search" aria-label="按名称查找" placeholder="在当前目录查找" name="q" value="${html(q)}">${submit('搜索')}
      </form>
    </div>
    <div class="sys-header"><nav class="sys-crumbs">${crumbs.join('<span>/</span>')}</nav>
    <div class="sys-tools">${dirLink('/etc', '系统配置')}${dirLink('/var/log', '日志')}${dirLink('/home', '用户')}${dirLink('/tmp', '临时文件')}${action('copy-path', '复制路径', 'sys-link')}</div></div>
    ${table(['名称', '大小', '权限', 'UID:GID', '修改时间', '操作'], rows, q ? '没有匹配的文件' : '此目录为空')}
    <div class="sys-footer">
      ${note('可在线编辑 128 KiB 内的 UTF-8 文本。')}
      <div class="sys-tools">${d.page > 1 ? `<a class="btn" href="${html(page(dir, q, d.page - 1))}">上一页</a>` : ''}
        <span>第 ${d.page} 页</span>
        ${d.more ? `<a class="btn" href="${html(page(dir, q, d.page + 1))}">下一页</a>` : ''}</div>
    </div>
    <dialog class="sys-dialog"></dialog>`,
  )
}

const packages = { ssh: 'openssh-server', fail2ban: 'fail2ban', swap: 'util-linux' }
function setup(d, tab) {
  const [name, ico] = sections[tab]
  return card(
    head(ico, name),
    `<div class="sys-align">
    <b>尚未安装 ${packages[tab]}</b>${note(
      d.apt
        ? '使用系统软件源安装。安装时可能会自动启动服务。'
        : '请通过终端使用当前发行版的软件包管理工具安装。',
    )}
    ${d.apt ? action('install', '安装 ' + packages[tab], 'primary') : ''}</div>`,
  )
}

function jailSettings(d) {
  if (!d.policy) return note(html(d.policyError || '无法读取规则参数'))
  const setting = (title, name, min, max) =>
    field(
      title,
      `<input type="number" required min="${min}" max="${max}" step="1" name="${name}" value="${html(d.policy[name])}">`,
    )
  return `<form class="sys-form" data-cmd="policy">
    <div class="formgrid">
      ${setting('失败次数 · maxretry', 'maxRetry', 1, 1000000)}
      ${setting('统计窗口（秒）· findtime', 'findTime', 1, 2147483647)}
      ${setting('封禁时长（秒）· bantime', 'banTime', -1, 2147483647)}
    </div>
    ${note('显示当前生效值。封禁时长填 -1 表示永久。保存后校验并重载本规则，保留原有 jail.local。')}
    <div class="sys-tools">${submit('保存防护规则', true)}${d.override ? action('reset-policy', '恢复继承设置') : ''}</div>
  </form>`
}

function fail2ban(d) {
  const controls = d.active
    ? action('reload', '重载规则') + action('stop', '停止服务', 'danger')
    : action('start', '启动并设为开机自启', 'primary')
  const info = card(
    head('shield', 'Fail2ban', status(d.active)),
    `<div class="sys-tools">${controls}</div>
    ${d.error ? `<pre>${html(d.error)}</pre>` : ''}
    ${d.active && !d.jail ? note('暂无启用的防护规则，请检查 jail.local。') : ''}`,
  )
  if (!d.jail) return info
  const state = d.status
  const tabs = d.jails.map(
    (j) =>
      `<a class="btn ${j === d.jail ? 'primary' : ''}" href="/system/fail2ban?name=${encodeURIComponent(j)}">${html(j)}</a>`,
  )
  const rows = state.ips.map(
    (ip) =>
      `<tr><td class="sys-mono">${html(ip)}</td><td>${action('unban', '解除封禁', 'sys-link', `data-ip="${html(ip)}"`)}</td></tr>`,
  )
  return (
    info +
    card(
      head('network', '防护规则'),
      `<div class="sys-tools">${tabs.join('')}</div>
    ${metrics([
      ['当前失败', html(state.failed ?? '—')],
      ['累计失败', html(state.totalFailed ?? '—')],
      ['当前封禁', html(state.banned ?? '—')],
      ['累计封禁', html(state.totalBanned ?? '—')],
    ])}
    ${jailSettings(d)}`,
    ) +
    card(
      head('lock-keyhole', html(d.jail) + ' · 封禁管理'),
      `
    <form class="sys-tools sys-ip" data-cmd="ip">
      <input name="value" required aria-label="IP 地址" placeholder="输入 IPv4 或 IPv6 地址">
      <select aria-label="IP 操作" name="op"><option value="unban">解除封禁</option><option value="ban">手动封禁</option></select>${submit('执行')}
    </form>
    ${table(['已封禁 IP', '操作'], rows, '当前规则下没有已封禁的 IP 地址')}
    ${Number(state.banned) > state.ips.length ? note('仅显示返回列表中的前 500 个有效 IP 地址。') : ''}`,
    )
  )
}

function swap(d) {
  const total = d.devices.reduce((n, v) => n + v.Total, 0)
  const used = d.devices.reduce((n, v) => n + v.Used, 0)
  const rows = d.devices.map(
    (v) => `<tr><td class="sys-mono">${html(v.Path)}</td><td>${html(v.Type)}</td>
    <td>${readable(v.Total)}</td><td>${readable(v.Used)}</td><td>${v.Priority}</td></tr>`,
  )
  const info = card(
    head('hard-drive', '交换设备', status(total > 0, '已启用', '未启用')),
    `
    ${metrics([
      ['交换总量', readable(total)],
      ['已使用', readable(used)],
      ['可用内存', readable(d.available)],
      ['根分区可用', readable(d.free)],
    ])}
    ${table(['路径', '类型', '总量', '已使用', '优先级'], rows, '暂无启用的交换设备')}`,
  )
  let controls
  if (d.exists && !d.managed) {
    controls = note('此路径已有其他文件，面板不会修改它。')
  } else if (d.active) {
    controls = `<div class="sys-line"><span>开机自动挂载 ${status(d.persistent, '已开启', '已关闭')}</span>
      ${action('persist', d.persistent ? '取消开机挂载' : '开机挂载')}</div>
      ${action('disable', '停用 Swap', 'danger')}`
  } else {
    controls = `<form class="sys-tools" data-cmd="${d.exists ? 'enable' : 'create'}">
      ${d.exists ? `<b>${readable(d.size)}</b>` : `<input aria-label="文件大小（MiB）" name="size" type="number" required min="1" value="512"><span>MiB</span>${[512, 1024, 2048].map((v) => action('swap-size', v === 512 ? '512 MiB' : v / 1024 + ' GiB', 'sys-link', `data-size="${v}"`)).join('')}`}
      <label class="sys-checkbox"><input type="checkbox" name="persist" ${d.persistent ? 'checked' : ''}>开机自动挂载</label>
      ${submit(d.exists ? '启用' : '创建并启用', true)}${d.exists ? action('remove', '删除文件', 'danger') : ''}
    </form>`
  }
  return (
    info +
    card(
      head('file-text', html(d.path), status(d.active, '已启用', '未启用')),
      controls + note('Swap 在内存紧张时借用磁盘空间。此处只操作面板创建的交换文件。'),
    )
  )
}

function fileProperties(dialog, d, cmd, i) {
  const file = d.entries[i]
  const rename = cmd === 'rename'
  dialog.classList.add('sys-small')
  dialog.innerHTML = `<form data-cmd="${cmd}-go" data-i="${i}" class="sys-form">
    ${head(rename ? 'pencil' : 'lock-keyhole', rename ? '重命名' : '修改权限')}
    ${note(html(at(d.path, file.name)))}
    ${rename ? field('新名称', `<input autofocus name="name" required value="${html(file.name)}">`) : field('权限（所有者、用户组、其他人）', `<input name="value" inputmode="numeric" pattern="[0-7]{3}" required value="${html(file.perm)}">`)}
    ${rename ? '' : `<div class="sys-tools">${(file.kind === 'dir' ? ['700 私有', '755 可浏览'] : ['600 私有', '644 可读', '755 可执行']).map((v) => action('perm', v, 'sys-link', `data-mode="${v.slice(0, 3)}"`)).join('')}</div>`}
    <div class="sys-error" role="alert" hidden></div>
    <div class="sys-tools">${action('cancel', '取消')}${submit('保存', true)}</div>
  </form>`
  dialog.showModal()
}

function editor(dialog, d, mode, file, text) {
  const folder = mode === 'mkdir',
    creating = mode !== 'edit'
  const title = folder ? '新建目录' : creating ? '新建文件' : at(d.path, file.name)
  dialog.classList.toggle('sys-small', folder)
  dialog.innerHTML = `<form data-cmd="${folder ? 'mkdir-go' : 'save'}" method="post" class="sys-form">
    ${head(folder ? 'folder' : 'file-text', html(title))}
    ${creating ? field('名称', '<input type="text" required maxlength="255" name="name" autocomplete="off" autofocus>') : ''}
    ${folder ? '' : `<textarea name="value" wrap="off" spellcheck="false" aria-label="文件内容" ${text?.protected ? 'readonly' : ''}></textarea>`}
    <div class="sys-error" role="alert" hidden></div>
    <div class="sys-tools">${folder ? '' : '<small class="muted">Ctrl / ⌘ + S 保存</small>'}${text?.protected ? '<label class="sys-unlock"><input type="checkbox" name="editSystem"> 编辑系统文件</label>' : ''}${action('cancel', '取消')}${submit(folder ? '创建目录' : '保存文件', true)}</div>
  </form>`
  const form = dialog.querySelector('form')
  form.dataset.file = creating ? '' : file.name
  form.dataset.version = text?.version || ''
  if (text?.protected) {
    const unlock = form.elements.editSystem
    const update = () => {
      form.elements.value.readOnly = !unlock.checked
      form.querySelector('[type=submit]').disabled = !unlock.checked
    }
    unlock.onchange = update
    update()
  }
  if (text) {
    form.elements.value.value = text.content
    if (text.content.includes('\r\n')) form.dataset.crlf = '1'
  }
  if (!folder) {
    const area = form.elements.value
    const original = area.value
    editorTools(form, area)
    dialog.oncancel = async (e) => {
      e.preventDefault()
      if (!area.readOnly && form.querySelector('[type=submit]').disabled) return
      if (
        area.value === original ||
        (await confirmAction('放弃修改', '文件有未保存的内容，确定关闭吗？', '放弃修改'))
      )
        dialog.close()
    }
    dialog.addEventListener(
      'close',
      () => {
        dialog.oncancel = null
      },
      { once: true },
    )
  }
  dialog.showModal()
}

function operation(tab, d, el, picked) {
  const cmd = el.dataset.cmd
  const body = { action: cmd, confirm: true }
  const f = el.tagName === 'FORM' ? Object.fromEntries(new FormData(el)) : {}
  const row = d.entries?.[el.dataset.i]
  const result = (title, detail, fields = {}) => ({ title, detail, body: { ...body, ...fields } })
  switch (cmd) {
    case 'install':
      return result(
        '安装 ' + packages[tab],
        '将更新 apt 软件包索引，从系统软件源安装软件及依赖项。服务可能会自动启动并打开监听端口。安装过程中关闭页面不会取消任务。',
      )
    case 'hostname':
      return result('修改主机名', `将主机名改为 ${f.value}。请检查服务及本地解析是否依赖旧名称。`, f)
    case 'timezone':
      return result('修改时区', `将系统时区改为 ${f.value}，按本地时间执行的计划任务可能受影响。`, f)
    case 'ntp':
      return result(
        d.ntp ? '关闭自动校时' : '开启自动校时',
        d.ntp ? '系统时间可能逐渐偏离。' : '校时服务可能会调整系统时间。',
        { value: String(!d.ntp) },
      )
    case 'clock':
      return result(
        '手动设置时间',
        `设置为服务器时区的 ${f.value.replace('T', ' ')}。时间跳变可能影响登录、证书和监控。`,
        { value: f.value.length === 16 ? f.value + ':00' : f.value },
      )
    case 'password':
      if (f.value !== f.repeat) throw Error('两次输入的新密码不同')
      return result(
        '修改系统密码',
        `更新本机账户 ${f.name} 的密码，现有密码会立即失效。已锁定密码的账户可能会重新启用。`,
        { value: f.value, name: f.name },
      )
    case 'hosts':
      return result('更新 Hosts', '将替换本机 /etc/hosts 文件，修改会影响本地名称解析。', {
        ...f,
        version: d.hostsVersion,
      })
    case 'dns':
      return result('更新 DNS', '将替换 resolv.conf 中的 DNS 地址。无效的地址会造成网络解析中断。', {
        ...f,
        version: d.dnsVersion,
      })
    case 'resolved':
      return result('应用临时 DNS', `临时覆盖 ${f.name} 的 DNS 地址，可能影响该网卡的域名解析。`, f)
    case 'start':
      return result(
        '启动服务',
        tab === 'ssh'
          ? '将启动 OpenSSH，请确认允许远程登录。'
          : '将启用 Fail2ban 并设为开机自启。请检查规则，避免误封自己的 IP 地址。',
      )
    case 'stop':
      return result('停止 Fail2ban', '防护将暂停，现有封禁可能解除。开机自启设置会保留。')
    case 'reload':
      return result(
        '校验并重载',
        tab === 'ssh'
          ? '将按磁盘上的配置重载 SSH。请保留可用的登录会话，并检查端口与认证规则。'
          : '将校验并应用磁盘上的 Fail2ban 规则。',
      )
    case 'validate':
      return result('测试 SSH 配置', '只校验配置，不重载 SSH。')
    case 'key-generate':
    case 'key-add':
    case 'key-remove':
    case 'configure':
      return sshOperation(d, cmd, f, el)
    case 'policy': {
      const policy = {
        maxRetry: Number(f.maxRetry),
        findTime: Number(f.findTime),
        banTime: Number(f.banTime),
      }
      if (policy.banTime === 0) throw Error('封禁时长应为正整数，永久封禁填 -1')
      const ban = policy.banTime === -1 ? '永久封禁' : '封禁 ' + policy.banTime + ' 秒'
      return result(
        '保存防护规则',
        `${d.jail} 在 ${policy.findTime} 秒内失败 ${policy.maxRetry} 次后${ban}。仅影响该规则，请避免误封自己。`,
        { name: d.jail, version: d.version, policy },
      )
    }
    case 'reset-policy':
      return result('恢复继承设置', `移除 ${d.jail} 的面板覆盖文件，并重新加载系统中的防护参数。`, {
        name: d.jail,
        version: d.version,
      })
    case 'ip': {
      const action = f.op === 'ban' ? '封禁' : '解封'
      return result(action + ' IP', `在 ${d.jail} 规则中${action} ${f.value}。`, {
        action: f.op,
        name: d.jail,
        value: f.value.trim(),
      })
    }
    case 'unban':
      return result('解除封禁', `在 ${d.jail} 规则中解除 ${el.dataset.ip} 的封禁。`, {
        name: d.jail,
        value: el.dataset.ip,
      })
    case 'create':
    case 'enable':
      return result(
        cmd === 'create' ? '创建并启用 Swap' : '启用 Swap',
        `${cmd === 'create' ? '将分配 ' + f.size + ' MiB 磁盘空间。' : ''}启用 ${d.path}，${f.persist ? '设置为' : '取消'}开机挂载。`,
        { size: Number(f.size || 0), persist: !!f.persist },
      )
    case 'disable':
      return result(
        '停用 Swap',
        '将交换页移回内存并取消开机挂载。操作可能造成短暂卡顿，内存不足时请先释放资源。',
      )
    case 'persist':
      return result('修改开机挂载', `将${d.persistent ? '删除' : '写入'} /etc/fstab 中的面板 Swap 挂载项。`, {
        persist: !d.persistent,
      })
    case 'rename-go':
    case 'chmod-go':
      return result(cmd === 'rename-go' ? '重命名' : '修改权限', '', {
        ...f,
        action: cmd.split('-')[0],
        path: at(d.path, row.name),
        version: row.version,
      })
    case 'remove':
      if (tab === 'swap') return result('删除交换文件', `永久删除 ${d.path} 并移除开机挂载项。`)
      return result(
        row.kind === 'dir' ? '删除目录' : '删除文件',
        row.kind === 'dir'
          ? `将永久删除 ${at(d.path, row.name)} 及其中的所有内容，此操作无法撤销。`
          : `将永久删除 ${at(d.path, row.name)}，此操作无法撤销。`,
        { path: at(d.path, row.name), version: row.version },
      )
    case 'upload':
    case 'mkdir-go':
    case 'save': {
      const name = picked?.name || el.dataset.file || f.name
      if (!name || name.includes('/') || name === '.' || name === '..')
        throw Error('请输入不包含路径分隔符的名称')
      const path = at(d.path, name)
      const mode = el.closest('.sys-page').querySelector('#sys-mode').value
      if (picked) {
        return {
          title: '上传文件',
          detail: `上传至 ${path}，大小 ${readable(picked.size)}。`,
          path,
          mode,
          body: picked,
        }
      }
      if (cmd === 'mkdir-go') return result('新建目录', `创建 ${path}。`, { action: 'mkdir', path })
      const value = el.dataset.crlf ? f.value.replaceAll('\n', '\r\n') : f.value
      if (new Blob([value]).size > 131072) throw Error('内容不能超过 128 KiB')
      return result(el.dataset.version ? '覆盖文件' : '新建文件', `保存至 ${path}，请确认文件内容和权限。`, {
        path,
        editSystem: !!f.editSystem,
        value,
        mode,
        version: el.dataset.version,
      })
    }
    default:
      throw Error('未知的操作')
  }
}

function bind(page, tab, d, api, refresh) {
  const dialog = page.querySelector('.sys-dialog')
  const upload = page.querySelector('#sys-upload')
  if (tab === 'ssh') bindSSH(page, d)
  const pw = page.querySelector('#password')
  if (pw) {
    const user = pw.elements.name
    user.onchange = () => {
      page.querySelector('#sys-user-keys').href = '/system/ssh?user=' + encodeURIComponent(user.value)
      pw.elements.repeat.value = pw.elements.value.value = ''
    }
    user.onchange()
  }
  function error(msg) {
    const target = dialog?.open && dialog.querySelector('.sys-error')
    if (!target) return toast(msg, 'error')
    target.textContent = msg
    target.hidden = false
  }
  let busy = false
  async function perform(el, picked) {
    if (busy) return
    const cmd = el.dataset.cmd
    busy = true
    const btn = picked
      ? page.querySelector('[data-cmd="pick"]')
      : el.tagName === 'FORM'
        ? el.querySelector('[type=submit]')
        : el
    const old = btn.innerHTML
    try {
      switch (cmd) {
        case 'refresh':
          return await refresh()
        case 'new-key':
        case 'import-key':
          return keyDialog(dialog, d, cmd === 'new-key')
        case 'copy-command':
          return await copyText(page.querySelector('.sys-ssh-command').textContent)
        case 'copy-path':
          return await copyText(d.path)
        case 'rename':
        case 'chmod':
          return fileProperties(dialog, d, cmd, el.dataset.i)
        case 'perm':
          el.form.elements.value.value = el.dataset.mode
          return
        case 'copy-key':
          return await copyText(d.keys[el.dataset.i].publicKey)
        case 'zone':
          page.querySelector('[data-cmd="timezone"] input').value = el.dataset.zone
          return
        case 'dns-preset':
          el.form.elements.value.value = [
            '223.5.5.5\n223.6.6.6',
            '119.29.29.29',
            '1.1.1.1\n1.0.0.1',
            '8.8.8.8\n8.8.4.4',
          ][el.dataset.i]
          return
        case 'swap-size':
          el.form.elements.size.value = el.dataset.size
          return
        case 'random': {
          const password = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(18))))
          pw.elements.value.value = pw.elements.repeat.value = password
          toast('已生成随机密码，请复制保存')
          return
        }
        case 'copy-password':
          return await copyText(pw.elements.value.value)
        case 'show-password': {
          const hide = pw.elements.value.type === 'text'
          pw.elements.repeat.type = pw.elements.value.type = hide ? 'password' : 'text'
          el.setAttribute('aria-pressed', String(!hide))
          el.innerHTML = hide ? icon('eye', 16) + '显示' : icon('eye-off', 16) + '隐藏'
          return
        }
        case 'cancel':
          if (dialog.oncancel) return dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
          return dialog.close()
        case 'pick':
          return upload.click()
        case 'create-text':
        case 'mkdir':
          return editor(dialog, d, cmd)
        case 'edit': {
          const file = d.entries[el.dataset.i]
          const text = await api('/api/system/text?path=' + encodeURIComponent(at(d.path, file.name)))
          return editor(dialog, d, cmd, file, text)
        }
      }
      const op = operation(tab, d, el, picked)
      if (
        (op.body?.editSystem ||
          !['validate', 'key-generate', 'key-add', 'mkdir-go', 'save', 'rename-go', 'chmod-go'].includes(
            cmd,
          )) &&
        !(await confirmAction(op.title, op.detail, op.title))
      )
        return
      btn.disabled = true
      btn.textContent = '处理中…'
      const result = picked
        ? await uploadSystemFile(api, op.path, picked, op.mode)
        : await api('/api/system/' + tab, op.body)
      if (picked && !result) return
      if (cmd === 'key-generate') return keyDownload(dialog, d, result, refresh)
      if (cmd === 'password') el.reset()
      if (dialog?.open) dialog.close()
      toast(cmd === 'validate' ? 'SSH 配置校验通过' : op.title + '成功')
      await refresh()
    } catch (e) {
      error(e.message)
    } finally {
      busy = false
      btn.disabled = false
      if (cmd !== 'show-password' && btn.innerHTML !== old) btn.innerHTML = old
    }
  }
  page.addEventListener('click', (e) => {
    const el = e.target.closest('button[data-cmd]')
    if (el) perform(el)
  })
  page.addEventListener('submit', (e) => {
    if (!e.target.dataset.cmd) return
    e.preventDefault()
    perform(e.target)
  })
  if (upload) {
    upload.addEventListener('change', () => {
      const file = upload.files[0]
      upload.value = ''
      if (!file) return
      upload.dataset.cmd = 'upload'
      perform(upload, file)
    })
  }
  const time = page.querySelector('time')
  if (time) {
    const origin = Date.parse(d.time + 'Z') - Date.now()
    const ticker = setInterval(() => {
      if (!time.isConnected) {
        clearInterval(ticker)
        return
      }
      time.textContent = new Date(Date.now() + origin).toISOString().slice(0, 19).replace('T', ' ')
    }, 1000)
  }
}

export async function renderSystem(root, tab, api) {
  if (!Object.hasOwn(sections, tab)) tab = 'host'
  const [title, ico, desc] = sections[tab]
  const route = '/api/system/' + tab + (['files', 'fail2ban', 'ssh'].includes(tab) ? location.search : '')
  async function refresh() {
    const d = await api(route)
    if (d.platform !== 'linux') {
      root.innerHTML = `<div class="sys-page">${card(head(ico, title), `<div class="sys-align"><b>需要 Linux 主机</b>${note(desc + '功能仅在 Linux 主机上可用。当前平台为 ' + html(d.platform) + '。')}</div>`)}</div>`
      return
    }
    if (tab === 'cleanup') return (await import('./system-cleanup.js')).renderCleanup(root, d, api)
    const content =
      d.installed === false
        ? setup(d, tab)
        : { host, network, files, ssh, fail2ban, swap }[tab](d, new URLSearchParams(location.search))
    root.innerHTML = `<div class="sys-page stack">
      <div class="sys-top"><h2>${title}</h2>${action('refresh', icon('refresh-cw', 15) + '刷新')}</div>
      ${!d.root && tab !== 'files' ? '<div class="sys-warning">以普通用户运行，仅支持查看系统状态。系统更改需要 root 权限。</div>' : ''}
      ${content}
    </div>`
    const el = root.firstElementChild
    if (!d.root && tab !== 'files')
      el.querySelectorAll('button:not([data-cmd="refresh"]), input, select, textarea').forEach(
        (node) => (node.disabled = true),
      )
    bind(el, tab, d, api, refresh)
  }
  try {
    await refresh()
  } catch (e) {
    root.innerHTML = `<div class="sys-page">${card(head(ico, title), `<div class="sys-align"><b>无法读取数据</b>${note(html(e.message))}<a class="btn" href="/system/${tab}">${tab === 'files' ? '返回根目录' : '重试'}</a></div>`)}</div>`
  }
}
