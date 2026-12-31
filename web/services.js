import { esc as h, options, bytes, toast } from './ui.js'
import { field, modal, note } from './service-dialog.js'
import { date, button, primary, danger, badge, table } from './service-table.js'
import { editSite, editConfig, siteRules } from './site-editor.js'

const short = (id) => h(id?.replace(/^sha256:/, '').slice(0, 12))
const name = (item) => item?.Names?.[0]?.replace(/^\//, '') || item?.Name || item?.domain || item?.Id || ''
const textArea = (label, key, placeholder) =>
  `<label>${label}<textarea name="${key}" rows="2" placeholder="${h(placeholder)}"></textarea></label>`
const logBox = (data) => `<pre class="svc-log" tabindex="0">${h(data || '暂无日志')}</pre>`
const logKinds = [
  ['access', '访问日志'],
  ['error', '错误日志'],
]
const logFilter =
  '<input type="search" data-filter aria-label="筛选日志" placeholder="按关键词筛选">' +
  '<span class="svc-muted" data-count></span><button type="button" class="svc-btn" data-export>下载筛选结果</button>'
const logLength = (value = '200') =>
  `<select aria-label="读取行数" name="tail">${options(
    ['50', '200', '500', '1000'].map((n) => [n, '最近 ' + n + ' 行']),
    value || '200',
  )}</select>`

function filterLog(root, data) {
  const filter = root.querySelector('[data-filter]')
  const pre = root.querySelector('pre')
  const download = root.querySelector('[data-export]')
  const count = root.querySelector('[data-count]')
  filter.oninput = () => {
    const key = filter.value.trim().toLowerCase()
    const result =
      key && data
        ? data
            .split('\n')
            .filter((line) => line.toLowerCase().includes(key))
            .join('\n')
        : data
    pre.textContent = result || (key && data ? '没有匹配的日志' : '暂无日志')
    count.textContent = (result ? result.trimEnd().split('\n').length : 0) + ' 行'
    download.disabled = !result
    download.onclick = () => {
      const a = document.createElement('a')
      a.download = 'serv-mgr-' + Date.now() + '.log'
      a.href = URL.createObjectURL(new Blob([result], { type: 'text/plain;charset=utf-8' }))
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 1000)
    }
    pre.scrollTop = pre.scrollHeight
  }
  filter.oninput()
}
const states = {
  running: '运行中',
  exited: '已退出',
  created: '已创建',
  paused: '已暂停',
  restarting: '重启中',
  dead: '已停止',
  removing: '移除中',
}

function serviceIcon(docker) {
  const path = docker
    ? '<path d="m12 2 9 5v10l-9 5-9-5V7zM3 7l9 5 9-5m-9 5v10M7.5 4.5l9 5v4"/>'
    : '<circle cx="12" cy="12" r="10"/><ellipse cx="12" cy="12" rx="4" ry="10"/><path d="M2 12h20M4 6.5h16M4 17.5h16"/>'
  return `<div class="svc-icon"><svg viewBox="0 0 24 24" width="28" height="28" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linejoin="round" aria-hidden="true">${path}</svg></div>`
}

function installView(docker, status) {
  const app = docker ? 'Docker' : 'Nginx'
  const intro = docker
    ? '安装后可以拉取镜像、运行容器、查看日志，管理本机存储卷和网络。'
    : '安装后可以创建静态网站、反向代理或重定向，编辑配置、绑定证书和查看日志。'
  return `<div class="svc-card svc-empty">
    ${serviceIcon(docker)}
    <h2>尚未安装 ${app}</h2>
    <p>${intro}</p>
    ${primary('install', '安装 ' + app, !status.installable)}
    ${note(status.installable ? '使用系统软件源安装，完成后启用开机自启。' : '自动安装需要使用 systemd 的 Debian 或 Ubuntu。其他 Linux 发行版请手动安装后刷新。')}
    ${button('refresh', '重新检测', 'svc-link')}
  </div>`
}

function dockerRows(tab, items) {
  if (tab === 'containers') {
    const running = items.filter((c) => c.State === 'running').length
    return table(
      '容器',
      ['名称 / ID', '运行状态', '镜像', '端口映射', '操作'],
      items,
      note(running + ' 个运行中') + primary('create', '创建容器'),
      (c) => {
        const ports = (c.Ports || [])
          .map((p) =>
            p.PublicPort
              ? h(
                  (p.IP?.includes(':') ? '[' + p.IP + ']' : p.IP || '*') +
                    ':' +
                    p.PublicPort +
                    ' → ' +
                    p.PrivatePort +
                    '/' +
                    p.Type,
                )
              : h(p.PrivatePort + '/' + p.Type),
          )
          .join('<br>')
        const active = ['running', 'restarting'].includes(c.State)
        const actions =
          c.State === 'paused'
            ? button('unpause', '恢复')
            : active
              ? button('restart', '重启') +
                button('stop', '停止') +
                (c.State === 'running' ? button('pause', '暂停') : '')
              : button('start', '启动') + danger('remove')
        return [
          `<b>${h(name(c))}</b>${note(short(c.Id))}`,
          badge(states[c.State] || c.State, c.State === 'running') + note(c.Status),
          h(c.Image),
          ports || '—',
          button('logs', '日志') + actions,
        ]
      },
      '点击「创建容器」，填写镜像名称即可运行。',
    )
  }
  if (tab === 'images') {
    return table(
      '镜像',
      ['仓库 / 标签', '镜像 ID', '大小', '创建日期', '操作'],
      items,
      primary('pull', '拉取镜像'),
      (i) => [
        i.RepoTags?.map(h).join('<br>') || '未标记',
        short(i.Id),
        bytes(i.Size, 2),
        date(i.Created),
        (i.RepoTags?.length ? button('create', '运行') : '') + danger('delete-image'),
      ],
      '本地暂无镜像。拉取镜像后即可使用。',
    )
  }
  if (tab === 'volumes') {
    return table(
      '存储卷',
      ['名称', '驱动', '创建时间', '操作'],
      items,
      primary('create-volume', '创建存储卷'),
      (v) => [
        h(v.Name),
        h(v.Driver),
        v.CreatedAt ? h(new Date(v.CreatedAt).toLocaleString('zh-CN')) : '—',
        danger('delete-volume'),
      ],
      '暂无存储卷。可使用命名卷持久保存容器数据。',
    )
  }
  return table(
    '网络',
    ['名称 / ID', '驱动', '作用域', '子网', '操作'],
    items,
    primary('create-network', '创建网络'),
    (n) => [
      `<b>${h(n.Name)}</b>${note(short(n.Id))}`,
      h(n.Driver),
      h(n.Scope),
      (n.IPAM?.Config || []).map((c) => h(c.Subnet)).join('<br>') || '—',
      ['bridge', 'host', 'none'].includes(n.Name) ? note('内置网络') : danger('delete-network'),
    ],
    '暂无网络。',
  )
}

function siteTargets(site) {
  if (site.formIssue) return note(site.formIssue)
  const targets = []
  if (site.kind === 'static') {
    targets.push(
      `<a href="/system/files?path=${encodeURIComponent(site.target)}&amp;mode=644" title="管理网站文件">${h(site.target)} ↗</a>${site.spa ? note('单页应用') : ''}`,
    )
  }
  if (site.kind === 'redirect')
    return h(site.redirectCode) + ' → ' + h(site.target) + (site.keepURI ? note('保留路径与参数') : '')
  const rules = siteRules(site)
  const paths = rules.map(
    (p) =>
      `<div class="site-mapping"><a href="${site.https ? 'https' : 'http'}://${h(site.domain)}${h(p.path)}" target="_blank" rel="noopener noreferrer">${h(p.path)}</a> → ${h(p.target)}${p.stripPrefix ? '（去前缀）' : ''}</div>`,
  )
  targets.push(...paths.slice(0, 2))
  if (paths.length > 2)
    targets.push(
      `<details><summary>另有 ${paths.length - 2} 条规则</summary>${paths.slice(2).join('')}</details>`,
    )
  return targets.join('') || '—'
}

function siteRows(tab, data, query) {
  const items = data.items || []
  if (tab === 'logs') {
    const domains = [['', 'Nginx 主日志'], ...items.filter((s) => s.kind).map((s) => [s.domain, s.domain])]
    return `<div class="svc-card"><div class="svc-bar"><h3>网站日志</h3><div class="svc-ops">
      <select name="domain" aria-label="选择网站">${options(domains, query.get('domain'))}</select>
      <select name="kind" aria-label="选择日志类型">${options(logKinds, query.get('kind'))}</select>
      ${logLength(query.get('tail'))}${logFilter}
      </div></div>${logBox(data.log)}</div>`
  }
  return table(
    '网站',
    ['域名', '类型', '目录 / 路径与目标', '访问协议', '操作'],
    items,
    primary('create', '创建网站', !data.status.running),
    (s) =>
      s.deleting
        ? [
            h(s.domain),
            badge('清理待完成', false),
            h(s.cleanupDirectory || '—'),
            '—',
            danger('delete', '重试删除'),
          ]
        : [
            `<a href="${s.https ? 'https' : 'http'}://${h(s.domain)}/" target="_blank" rel="noopener noreferrer">${h(s.domain)} ↗</a>${s.issue ? note(s.issue) : ''}`,
            ({ proxy: '反向代理', static: '静态网站', redirect: '重定向' }[s.kind] || '—') +
              (s.custom ? '<br>' + badge('自定义', false) : ''),
            siteTargets(s),
            s.kind && !s.formIssue
              ? s.https
                ? badge('HTTPS') + (s.expires ? note(date(s.expires) + ' 到期') : '')
                : button('enable-https', '启用 HTTPS', '', !data.status.running)
              : '—',
            s.kind
              ? (s.formIssue ? '' : button('edit', '编辑')) +
                (s.https && !s.formIssue
                  ? `<a class="svc-link" href="/sites/certificates?domain=${encodeURIComponent(s.domain)}">证书</a>`
                  : '') +
                button('config', '配置文件') +
                button('site-log', '日志') +
                danger('delete')
              : '—',
          ],
    '点击「创建网站」发布网页、转发请求或设置跳转。此处仅显示面板创建的网站。',
  )
}

function shell(docker, tab, data, query) {
  const app = docker ? 'Docker' : 'Nginx'
  const s = data.status
  if (!s.installed) return installView(docker, s)
  const controls = !s.running
    ? primary(docker ? 'start-engine' : 'start-server', '启动 ' + app)
    : docker
      ? ''
      : button('test', '检查配置') + button('reload', '重载配置')
  return `<div class="svc-card svc-bar"><div class="svc-ops">${serviceIcon(docker)}
    <h2>${app}</h2>${note(s.version)}${badge(s.running ? '运行中' : '未运行', s.running)}</div>
    <div class="svc-ops">${docker ? '' : button('global', '全局配置') + button('default-site', '默认站点')}${controls}${button('refresh', '刷新')}</div></div>
    ${s.issue ? '<div class="svc-error">' + h(s.issue) + '</div>' : ''}
    ${docker ? (s.running ? dockerRows(tab, data.items || []) : '') : siteRows(tab, data, query)}`
}

function containerForm(image) {
  return (
    `<div class="svc-split">
      ${field('镜像名称', 'image', 'nginx:alpine', image, 'required list="local-images"')}
      ${field('容器名称', 'name', '默认使用镜像名', '', '')}
    </div><datalist id="local-images"></datalist>
    <div class="svc-between"><label class="svc-check"><input type="checkbox" name="pullMissing" checked>本地没有时自动拉取</label>
    ${image ? '' : '<button type="button" class="svc-link" data-example>填入 Nginx 示例</button>'}</div>
    <label>网络<select name="network">${options([
      ['bridge', '桥接 · 映射指定端口'],
      ['host', '主机 · 直接使用主机网络'],
      ['none', '无网络'],
    ])}</select></label>
    <section class="svc-mappings">
      <div class="svc-between"><b>端口映射</b><button type="button" class="svc-link" data-add>＋ 添加端口</button></div>
      <div class="svc-port-grid svc-muted"><span>主机端口</span><span></span><span>容器端口</span><span>协议</span></div>
      <div data-ports></div>
      <label class="svc-check"><input type="checkbox" name="public">允许其他设备访问（默认仅本机）</label>
    </section>
    <div class="svc-muted" data-preview></div>
    <details><summary>重启、内存、存储与环境变量</summary>` +
    `<div class="svc-split"><label>重启策略<select name="restart">${options([
      ['unless-stopped', '除非手动停止'],
      ['on-failure', '失败时重启'],
      ['always', '始终重启'],
      ['no', '不重启'],
    ])}</select></label>${field('内存上限 (MiB)', 'memoryMB', '0 表示不限', '', 'type="number" min="0"')}</div>` +
    textArea('存储卷或主机目录 → 容器目录（:ro 为只读）', 'mounts', 'data:/data\n/srv/config:/etc/app:ro') +
    textArea('环境变量 · 每行一项', 'env', 'TZ=Asia/Shanghai') +
    '</details>'
  )
}

function containerHelp(form, api) {
  const { image, network, public: external } = form.elements
  const rows = form.querySelector('[data-ports]')
  const section = form.querySelector('.svc-mappings')
  const preview = form.querySelector('[data-preview]')
  const add = (host = '', port = '') => {
    const row = document.createElement('div')
    row.className = 'svc-port-grid'
    const input = (label, placeholder, value) =>
      `<input type="number" inputmode="numeric" min="1" max="65535" aria-label="${label}" placeholder="${placeholder}" value="${value}">`
    row.innerHTML =
      input('主机端口', 8080, host) +
      '<span>→</span>' +
      input('容器端口', 80, port) +
      '<select aria-label="协议"><option>TCP</option><option>UDP</option></select><button type="button" class="svc-link" aria-label="删除端口映射">×</button>'
    row.querySelector('button').onclick = () => {
      row.remove()
      update()
    }
    rows.append(row)
    return row.querySelector('input')
  }
  function update() {
    section.hidden = ['host', 'none'].includes(network.value)
    for (const el of section.querySelectorAll('input,select')) el.disabled = section.hidden
    if (section.hidden) {
      preview.textContent =
        network.value === 'host' ? '容器与主机共用端口，应用直接监听主机地址。' : '容器仅使用内部回环地址。'
      return
    }
    const hints = []
    for (const row of rows.children) {
      const [host, target, proto] = row.querySelectorAll('input,select')
      host.required = !!target.value
      target.required = !!host.value
      if (host.value && target.value)
        hints.push(
          (external.checked ? '服务器 IP' : '127.0.0.1') +
            ':' +
            host.value +
            ' → ' +
            target.value +
            '/' +
            proto.value,
        )
    }
    preview.textContent = hints.join('，') || '无需对外提供服务时可留空。'
  }
  const example = form.querySelector('[data-example]')
  if (example)
    example.onclick = () => {
      image.value = 'nginx:alpine'
      network.value = 'bridge'
      rows.replaceChildren()
      add(8080, 80)
      update()
    }
  form.querySelector('[data-add]').onclick = () => {
    add().focus()
    update()
  }
  form.oninput = update
  add()
  update()
  // These are suggestions. Creating a container still works when listing fails.
  api('/api/docker/images')
    .then(({ items }) => {
      for (const item of items || [])
        for (const tag of item.RepoTags || []) form.querySelector('datalist').append(new Option(tag, tag))
    })
    .catch(() => {})
  api('/api/docker/networks')
    .then(({ items }) => {
      for (const { Name } of items || [])
        if (!['host', 'none', 'bridge'].includes(Name)) network.add(new Option(Name, Name))
    })
    .catch(() => {})
}

export async function renderServices(root, section, tab, api) {
  const docker = section === 'docker'
  const app = docker ? 'Docker' : 'Nginx'
  const base = docker ? '/api/docker/' : '/api/sites/'
  const query = new URLSearchParams()
  const view = document.createElement('section')
  view.className = 'svc'
  root.replaceChildren(view)
  let data,
    ticket = 0,
    search = ''
  async function refresh(message = '') {
    const id = ++ticket
    view.setAttribute('aria-busy', 'true')
    if (!data) view.textContent = '正在检查 ' + app + '…'
    try {
      const result = await api(base + tab + (query.size ? '?' + query : ''))
      if (id !== ticket) return
      data = result
      view.innerHTML =
        (message ? `<div role="status" class="svc-success">${h(message)}</div>` : '') +
        shell(docker, tab, data, query)
      const input = view.querySelector('[type=search]:not([data-filter])')
      if (input) {
        input.value = search
        input.oninput = () => {
          search = input.value
          const key = search.trim().toLowerCase()
          let count = 0
          for (const row of view.querySelectorAll('[data-row]')) {
            row.hidden = !!key && !row.textContent.toLowerCase().includes(key)
            if (!row.hidden) count++
          }
          view.querySelector('.svc-none').hidden = !!count
        }
        input.oninput()
      }
      if (tab === 'logs') {
        for (const select of view.querySelectorAll('select'))
          select.onchange = () => {
            query.set(select.name, select.value)
            refresh()
          }
        const filter = view.querySelector('[data-filter]')
        if (filter) {
          filter.value = search
          filterLog(view, data.log)
          filter.addEventListener('input', () => {
            search = filter.value
          })
        }
      }
    } catch (err) {
      if (id !== ticket) return
      view.innerHTML = `<div class="svc-card svc-bar"><div class="svc-error" role="alert">${h(err.message)}</div>${button('refresh', '重试')}</div>`
    } finally {
      if (id === ticket) view.removeAttribute('aria-busy')
    }
  }

  async function logs(item, site) {
    const source = site
      ? `<select name="kind" aria-label="选择日志类型">${options(logKinds, item.noAccessLog ? 'error' : 'access')}</select>`
      : `<select name="stream" aria-label="容器输出"><option value="both">全部输出</option><option value="stdout">标准输出</option><option value="stderr">标准错误</option></select>
        <label class="svc-check"><input type="checkbox" name="timestamps" checked>时间戳</label>`
    const tools = `<div class="svc-ops">${source}${logLength()}
      <label class="svc-check"><input type="checkbox" name="auto">每 5 秒刷新</label>
      <button type="button" class="svc-btn" data-reload>刷新</button>
      </div><div class="svc-ops">${logFilter}</div>`
    const form = modal(view, name(item) + ' · 日志', tools + logBox('正在读取…'))
    const pre = form.querySelector('pre')
    let request = 0,
      timer
    const auto = form.elements.auto
    function schedule() {
      clearTimeout(timer)
      if (auto.checked && form.isConnected)
        timer = setTimeout(() => (document.hidden ? schedule() : read(true)), 5000)
    }
    async function read(background = false) {
      clearTimeout(timer)
      const id = ++request
      const query = site
        ? { domain: item.domain, kind: form.elements.kind.value }
        : {
            id: item.Id,
            stream: form.elements.stream.value,
            timestamps: form.elements.timestamps.checked ? '1' : '0',
          }
      query.tail = form.elements.tail.value
      if (!background) pre.textContent = '正在读取…'
      const filter = form.querySelector('[data-filter]')
      const download = form.querySelector('[data-export]')
      download.disabled = true
      filter.oninput = null
      try {
        const res = await api(base + 'logs?' + new URLSearchParams(query))
        if (id !== request || !form.isConnected) return
        const paused = background && pre.scrollTop + pre.clientHeight < pre.scrollHeight - 5
        const top = pre.scrollTop
        filterLog(form, site ? res.log : res.items)
        if (paused) pre.scrollTop = top
      } catch (e) {
        if (id === request) {
          pre.textContent = e.message
          form.querySelector('[data-count]').textContent = ''
          auto.checked = false
        }
      } finally {
        if (id === request) schedule()
      }
    }
    for (const field of form.querySelectorAll('select,[name=timestamps]')) field.onchange = () => read()
    form.querySelector('[data-reload]').onclick = () => read()
    auto.onchange = schedule
    form.closest('dialog').addEventListener('close', () => clearTimeout(timer))
    await read()
  }

  view.onclick = async (event) => {
    const btn = event.target.closest('[data-op]')
    if (!btn || btn.disabled) return
    const op = btn.dataset.op
    if (op === 'refresh') {
      refresh()
      return
    }
    const item = data.items?.[btn.closest('[data-row]')?.dataset.row]
    if (op === 'config' || op === 'global' || op === 'default-site') {
      editConfig(view, item, api, refresh, { global: 'main', 'default-site': 'default' }[op])
      return
    }
    if (op === 'logs' || op === 'site-log') {
      logs(item, op === 'site-log')
      return
    }
    const text = btn.textContent
    if (op === 'enable-https') {
      btn.disabled = true
      btn.textContent = '正在绑定…'
      try {
        await api('/api/sites/certificate-action', { op: 'auto-bind', domain: item.domain })
        if (view.isConnected) await refresh(`已启用 ${item.domain} 的 HTTPS`)
      } catch (err) {
        if (view.isConnected) toast(err.message, 'error')
      } finally {
        btn.disabled = false
        btn.textContent = text
      }
      return
    }
    const payload = { op }
    if (item) {
      if (!docker) {
        payload.domain = item.domain
        payload.revision = item.revision
      } else if (op === 'delete-volume') payload.name = item.Name
      else if (op !== 'create') payload.id = item.Id
    }
    const save = async (fields, form) => {
      if (op === 'create' && docker) {
        fields.image = fields.image.trim()
        fields.name = fields.name.trim() || fields.image.split('/').pop().split(':')[0]
        fields.pullMissing = !!fields.pullMissing
        fields.public = !!fields.public
        fields.memoryMB = Number(fields.memoryMB || 0)
        fields.ports = [...form.querySelectorAll('[data-ports] .svc-port-grid')]
          .map((row) => {
            const [host, target, proto] = row.querySelectorAll('input,select')
            if (host.disabled || (!host.value && !target.value)) return ''
            return Number(host.value) + ':' + Number(target.value) + '/' + proto.value.toLowerCase()
          })
          .filter(Boolean)
          .join(' ')
        if (fields.pullMissing) form.querySelector('[type=submit]').textContent = '检查镜像并启动…'
      }
      const result = await api(base + 'action', { ...payload, ...fields })
      if (op === 'create') search = ''
      if (view.isConnected) await refresh([text + '成功', ...(result?.warnings || [])].join('\n'))
    }
    let title = text
    let content
    let submit = text
    if (op === 'create' && docker) {
      const form = modal(view, '创建容器', containerForm(item?.RepoTags?.[0]), '创建并启动', save)
      containerHelp(form, api)
      return
    } else if (op === 'create' || op === 'edit') {
      editSite(view, item, api, save)
      return
    } else if (!docker && op === 'delete') {
      const description = item.deleting ? '网站已下线，可继续清理剩余数据。' : '将移除网站配置并重载 Nginx。'
      modal(
        view,
        '删除网站 · ' + item.domain,
        `<p>${description}</p>
        <label class="svc-check"><input type="checkbox" name="purge" checked>同时清理网站数据</label>
        ${note('永久删除专用站点目录、访问及错误日志（含轮转文件），以及该域名的专用证书和续签记录。')}
        ${item.cleanupDirectory ? `<p class="svc-muted">站点目录 <code>${h(item.cleanupDirectory)}</code></p>` : ''}`,
        '确认删除',
        (fields) => save({ purge: !!fields.purge }),
        true,
      )
      return
    } else if (op === 'pull') {
      content =
        field('镜像名称', 'image', 'nginx:alpine') +
        note('支持公开仓库。省略标签时拉取 latest，耗时取决于网络状况。')
    } else if (op === 'create-volume' || op === 'create-network') {
      content = field(op === 'create-volume' ? '存储卷名称' : '桥接网络名称', 'name', 'my-app')
    } else {
      title = text + (item ? ' · ' + (item.RepoTags?.[0] || name(item)) : '')
      const help = {
        install:
          '将更新 APT 索引，安装 ' +
          (docker ? 'docker.io' : 'nginx') +
          ' 及其依赖，启动服务并设置开机自启。请等待安装完成。',
        'delete-image': '将移除本地镜像。正在使用的镜像不会强制删除。',
        'delete-volume': '卷内数据将永久删除，此操作无法撤销。请确认已有备份。',
        'delete-network': '将删除此网络。仍在使用的网络无法移除。',
        remove: '容器内未持久化的数据将被删除，挂载的存储卷保留。',
        reload: '将检查所有配置。校验通过后重载 Nginx。',
        test: '执行 nginx -t 检查本机所有 Nginx 配置。',
        stop: '容器停止期间将无法提供服务。',
        restart: '容器重启会短暂中断服务。',
        pause: '暂停期间容器将不再处理请求。',
      }
      content = `<p>${h(help[op] || '确认' + title + '？')}</p>`
      submit = '确认' + text
    }
    modal(view, title, content, submit, save, btn.classList.contains('svc-danger'))
  }
  await refresh()
}
