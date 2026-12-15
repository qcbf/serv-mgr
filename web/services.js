const h = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  )
const date = (ts) => (ts ? new Date(ts * 1000).toLocaleDateString('zh-CN') : '—')
const size = (bytes) =>
  bytes >= 2 ** 30 ? (bytes / 2 ** 30).toFixed(2) + ' GiB' : (bytes / 2 ** 20).toFixed(1) + ' MiB'
const short = (id) => h(id?.replace(/^sha256:/, '').slice(0, 12))
const name = (item) => item?.Names?.[0]?.replace(/^\//, '') || item?.Name || item?.domain || item?.Id || ''
const button = (op, text, style = '', disabled = false) =>
  `<button type="button" data-op="${op}" class="svc-btn ${style}" ${disabled ? 'disabled' : ''}>${h(text)}</button>`
const primary = (op, text, disabled) => button(op, text, 'svc-primary', disabled)
const danger = (op, text = '删除') => button(op, text, 'svc-danger')
const badge = (value, ok = true) => `<span class="svc-badge ${ok ? 'svc-on' : ''}">${h(value)}</span>`
const note = (text) => `<div class="svc-muted">${h(text)}</div>`
const options = (values, selected) =>
  values
    .map(
      ([value, label]) =>
        `<option value="${h(value)}" ${value === selected ? 'selected' : ''}>${h(label)}</option>`,
    )
    .join('')
const field = (label, key, placeholder, value = '', attrs = 'required') =>
  `<label>${label}<input name="${key}" placeholder="${h(placeholder)}" value="${h(value)}" ${attrs}></label>`
const textArea = (label, key, placeholder) =>
  `<label>${label}<textarea name="${key}" rows="2" placeholder="${h(placeholder)}"></textarea></label>`
const logBox = (data) => `<pre class="svc-log" tabindex="0">${h(data || '暂无日志')}</pre>`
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
    : '安装后可以创建静态网站或反向代理，查看访问日志，并通过 Certbot 申请和续签证书。'
  return `<div class="svc-card svc-empty">
    ${serviceIcon(docker)}
    <h2>尚未安装 ${app}</h2>
    <p>${intro}</p>
    ${primary('install', '安装 ' + app, !status.installable)}
    ${note(status.installable ? '使用系统软件源安装，完成后启用开机自启。' : '自动安装需要使用 systemd 的 Debian 或 Ubuntu。其他 Linux 发行版请手动安装后刷新。')}
    ${button('refresh', '重新检测', 'svc-link')}
  </div>`
}

function table(title, headers, items, controls, cells, empty) {
  const rows = items
    .map(
      (item, i) =>
        `<tr data-row="${i}">${cells(item)
          .map(
            (v, j) =>
              `<td data-label="${h(headers[j])}">${j === headers.length - 1 ? '<div class="svc-ops">' + v + '</div>' : '<div>' + v + '</div>'}</td>`,
          )
          .join('')}</tr>`,
    )
    .join('')
  return `<div class="svc-card"><div class="svc-bar">
    <h3>${title}<span class="svc-count">${items.length}</span></h3>
    <div class="svc-ops">${items.length ? '<input type="search" aria-label="搜索当前列表" placeholder="搜索当前列表">' : ''}${controls}</div>
    </div><div class="svc-scroll"><table><thead><tr>${headers.map((t) => '<th>' + t + '</th>').join('')}</tr></thead>
    <tbody>${rows}</tbody></table></div>
    <div class="svc-none" ${items.length ? 'hidden' : ''}>${items.length ? '未找到匹配的记录' : empty}</div></div>`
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
        size(i.Size),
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

function siteRows(tab, data, query) {
  const items = data.items || []
  if (tab === 'logs') {
    const domains = [['', 'Nginx 主日志'], ...items.filter((s) => s.kind).map((s) => [s.domain, s.domain])]
    return `<div class="svc-card"><div class="svc-bar"><h3>最近 200 行</h3><div class="svc-ops">
      <select name="domain" aria-label="选择网站">${options(domains, query.get('domain'))}</select>
      <select name="kind" aria-label="选择日志类型">${options(
        [
          ['access', '访问日志'],
          ['error', '错误日志'],
        ],
        query.get('kind'),
      )}</select>
      </div></div>${logBox(data.log)}</div>`
  }
  if (tab === 'certificates') {
    const timer = data.timer
      ? '<div class="svc-ops">' + badge('自动续签已启用') + button('disable-timer', '关闭自动续签') + '</div>'
      : data.certbot
        ? primary('enable-timer', '启用自动续签')
        : primary('install-certbot', '安装 Certbot', !data.status.installable)
    return (
      `<div class="svc-card svc-bar"><div><h3>Let’s Encrypt</h3>
      ${note(data.timer ? 'Certbot 定时检查证书，续签成功后重载 Nginx。' : data.certbot ? '可直接申请证书。启用自动续签后，无需手动检查到期时间。' : '先安装 Certbot，再为已解析到本机的域名申请证书。')}</div>${timer}</div>` +
      table(
        '网站证书',
        ['域名', '状态', '签发机构', '到期日期', '操作'],
        items,
        '',
        (s) => {
          const left = Math.ceil((s.expires * 1000 - Date.now()) / 86400000)
          const state = s.issue
            ? note(s.issue)
            : !s.https
              ? badge('未启用', false)
              : badge(left <= 0 ? '已过期' : '剩余 ' + left + ' 天', left > 14)
          return [
            h(s.domain),
            state,
            h(s.issuer || '—'),
            date(s.expires),
            !s.kind
              ? '—'
              : s.https
                ? button('renew', '检查续期', '', !data.certbot) + danger('disable-https', '关闭 HTTPS')
                : button('issue', '申请并启用', '', !data.certbot || !data.status.running),
          ]
        },
        '请先在<a href="/sites/list">网站列表</a>创建网站，再为域名申请证书。',
      )
    )
  }
  return table(
    '网站',
    ['域名', '类型', '目录 / 上游地址', '访问协议', '操作'],
    items,
    primary('create', '创建网站', !data.status.running),
    (s) => [
      `<a href="${s.https ? 'https' : 'http'}://${h(s.domain)}/" target="_blank" rel="noopener noreferrer">${h(s.domain)} ↗</a>${s.issue ? note(s.issue) : ''}`,
      s.kind === 'proxy' ? '反向代理' : s.kind === 'static' ? '静态网站' : '—',
      s.kind === 'static'
        ? `<a href="/system/files?path=${encodeURIComponent(s.target)}&amp;mode=644" title="管理网站文件">${h(s.target)} ↗</a>${s.spa ? note('单页应用') : ''}`
        : h(s.target) || '—',
      s.kind
        ? `<a href="/sites/certificates?domain=${encodeURIComponent(s.domain)}">${s.https ? badge('HTTPS') + note(date(s.expires) + ' 到期') : '启用 HTTPS'}</a>`
        : '—',
      s.kind ? button('edit', '编辑') + button('site-log', '日志') + danger('delete') : '—',
    ],
    '点击「创建网站」发布网页或转发到本机服务。手动配置的网站不在此列。',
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
    <div class="svc-ops">${controls}${button('refresh', '刷新')}</div></div>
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

function siteForm(s) {
  return (
    field('域名', 'domain', 'example.com', s?.domain, s ? 'readonly' : 'required') +
    `<label>网站类型<select name="kind">${options(
      [
        ['static', '静态网站'],
        ['proxy', '反向代理'],
      ],
      s?.kind,
    )}</select></label>
    <label data-container hidden>从运行中的容器选择<select><option value="">手动填写</option></select></label>
    <label><span class="svc-target"></span><input name="target" value="${h(s?.target)}" required></label>
    <label class="svc-check" data-static><input type="checkbox" name="spa" ${s?.spa ? 'checked' : ''}>单页应用（找不到路径时返回 index.html）</label>
    <div class="svc-help svc-muted"></div>` +
    note('保存时校验并重载 Nginx，失败时恢复原配置。')
  )
}

function siteHelp(form, api) {
  const { kind, target, domain } = form.elements
  const selector = form.querySelector('[data-container] select')
  const saved = { [kind.value]: target.value }
  let last = '',
    fetched = false
  function update() {
    const proxy = kind.value === 'proxy'
    form.querySelector('[data-static]').hidden = proxy
    selector.parentElement.hidden = !proxy || selector.length === 1
    form.querySelector('.svc-target').textContent = proxy ? '上游地址' : '网站目录'
    form.querySelector('.svc-help').textContent = proxy
      ? '本机服务只需填端口号。也可填写 HTTP 或 HTTPS 地址，不含路径。'
      : '自动创建目录，保存后点击目录上传 index.html。'
    target.placeholder = proxy ? '8080 或 http://127.0.0.1:8080' : '/var/www/example.com'
    if (!proxy && (!target.value || target.value === last)) {
      last = domain.value.trim() ? '/var/www/' + domain.value.trim().toLowerCase() : ''
      target.value = last
    }
    if (proxy && !fetched) {
      fetched = true
      api('/api/docker/containers')
        .then(({ items }) => {
          for (const item of items || []) {
            if (item.State !== 'running') continue
            for (const p of item.Ports || []) {
              if (!p.PublicPort || p.Type !== 'tcp') continue
              const ip =
                !p.IP || p.IP === '0.0.0.0'
                  ? '127.0.0.1'
                  : p.IP === '::'
                    ? '[::1]'
                    : p.IP.includes(':')
                      ? '[' + p.IP + ']'
                      : p.IP
              const addr = ip + ':' + p.PublicPort
              selector.add(new Option(name(item) + ' · ' + addr + ' → ' + p.PrivatePort, 'http://' + addr))
            }
          }
          selector.parentElement.hidden = kind.value !== 'proxy' || selector.length === 1
        })
        .catch(() => {})
    }
  }
  selector.onchange = () => {
    target.value = selector.value
    saved.proxy = target.value
  }
  target.oninput = () => {
    selector.value = ''
    saved[kind.value] = target.value
  }
  kind.onchange = () => {
    target.value = saved[kind.value] || ''
    update()
  }
  domain.oninput = update
  update()
}

function modal(view, title, content, submit, save, dangerous = false) {
  const dialog = document.createElement('dialog')
  dialog.className = 'svc-dialog'
  dialog.setAttribute('aria-label', title)
  dialog.innerHTML = `<form autocomplete="off"><div class="svc-bar"><h3>${h(title)}</h3>
    <button type="button" class="svc-x" aria-label="关闭">×</button></div>
    <div class="svc-form">${content}<div class="svc-error" role="alert" hidden></div></div>
    <div class="svc-footer"><button type="button" class="svc-btn" data-dismiss>${save ? '取消' : '关闭'}</button>
    ${save ? '<button class="svc-btn ' + (dangerous ? 'svc-critical' : 'svc-primary') + '" type="submit">' + h(submit) + '</button>' : ''}</div>
    </form>`
  view.append(dialog)
  const form = dialog.querySelector('form')
  const error = form.querySelector('.svc-error')
  const run = form.querySelector('[type=submit]')
  const close = () => dialog.close()
  form.querySelector('.svc-x').onclick = close
  form.querySelector('[data-dismiss]').onclick = close
  dialog.onclose = () => dialog.remove()
  dialog.oncancel = (e) => {
    if (run?.disabled) e.preventDefault()
  }
  form.onsubmit = async (e) => {
    e.preventDefault()
    if (!save || run.disabled) return
    const fields = Object.fromEntries(new FormData(form))
    const buttons = [...form.querySelectorAll('button')]
    buttons.forEach((b) => (b.disabled = true))
    run.textContent = '执行中…'
    error.hidden = true
    try {
      await save(fields, form)
      close()
    } catch (err) {
      error.textContent = err.message
      error.hidden = false
      error.scrollIntoView({ block: 'nearest' })
    } finally {
      buttons.forEach((b) => (b.disabled = false))
      run.textContent = submit
    }
  }
  dialog.showModal()
  return form
}

export async function renderServices(root, section, tab, api) {
  const docker = section === 'docker'
  const app = docker ? 'Docker' : 'Nginx'
  const base = docker ? '/api/docker/' : '/api/sites/'
  const tabs = docker ? ['containers', 'images', 'networks', 'volumes'] : ['list', 'certificates', 'logs']
  if (!tabs.includes(tab)) tab = tabs[0]
  const query = new URLSearchParams()
  const view = document.createElement('section')
  view.className = 'svc'
  root.replaceChildren(view)
  let data,
    ticket = 0,
    search = tab === 'certificates' ? new URLSearchParams(location.search).get('domain') || '' : ''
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
      const input = view.querySelector('[type=search]')
      if (input) {
        input.value = search
        input.oninput = () => {
          search = input.value
          const key = search.trim().toLowerCase()
          let count = 0
          for (const row of view.querySelectorAll('[data-row]')) {
            row.hidden = !row.textContent.toLowerCase().includes(key)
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
        const pre = view.querySelector('.svc-log')
        if (pre) pre.scrollTop = pre.scrollHeight
      }
    } catch (err) {
      if (id !== ticket) return
      view.innerHTML = `<div class="svc-card svc-bar"><div class="svc-error" role="alert">${h(err.message)}</div>${button('refresh', '重试')}</div>`
    } finally {
      if (id === ticket) view.removeAttribute('aria-busy')
    }
  }

  async function logs(item, site) {
    const form = modal(view, name(item) + ' · 最近 200 行', logBox('正在读取…'))
    const pre = form.querySelector('pre')
    try {
      const res = await api(
        base + 'logs?' + new URLSearchParams(site ? { domain: item.domain } : { id: item.Id }),
      )
      pre.textContent = (site ? res.log : res.items) || '暂无日志'
      pre.scrollTop = pre.scrollHeight
    } catch (e) {
      pre.textContent = e.message
    }
  }

  view.onclick = (event) => {
    const btn = event.target.closest('[data-op]')
    if (!btn || btn.disabled) return
    const op = btn.dataset.op
    if (op === 'refresh') {
      refresh()
      return
    }
    const item = data.items?.[btn.closest('[data-row]')?.dataset.row]
    if (op === 'logs' || op === 'site-log') {
      logs(item, op === 'site-log')
      return
    }
    const text = btn.textContent
    const payload = { op }
    if (item) {
      if (!docker) payload.domain = item.domain
      else if (op === 'delete-volume') payload.name = item.Name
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
      } else if (!docker && (op === 'create' || op === 'edit')) {
        fields.spa = fields.kind === 'static' && !!fields.spa
      }
      await api(base + 'action', { ...payload, ...fields })
      if (op === 'create') search = ''
      if (view.isConnected) await refresh(op === 'renew' ? '已检查续签，仅在到期前更新。' : text + '成功')
    }
    let title = text
    let content
    let submit = text
    if (op === 'create' && docker) {
      const form = modal(view, '创建容器', containerForm(item?.RepoTags?.[0]), '创建并启动', save)
      containerHelp(form, api)
      return
    } else if (op === 'create' || op === 'edit') {
      const form = modal(view, op === 'edit' ? '编辑网站' : '创建网站', siteForm(item), '保存并重载', save)
      siteHelp(form, api)
      return
    } else if (op === 'pull') {
      content =
        field('镜像名称', 'image', 'nginx:alpine') +
        note('支持公开仓库。省略标签时拉取 latest，耗时取决于网络状况。')
    } else if (op === 'create-volume' || op === 'create-network') {
      content = field(op === 'create-volume' ? '存储卷名称' : '桥接网络名称', 'name', 'my-app')
    } else if (op === 'issue') {
      title = '为 ' + item.domain + ' 启用 HTTPS'
      content =
        field('联系邮箱（选填）', 'email', 'admin@example.com', '', 'type="email"') +
        `<p>将域名解析到本机，开放 80 端口用于验证、443 端口用于 HTTPS。提交即同意 <a href="https://letsencrypt.org/repository/" target="_blank" rel="noopener noreferrer">Let’s Encrypt 服务条款</a>。签发成功后自动跳转至 HTTPS。</p>` +
        note(data.timer ? '自动续签已启用。' : '当前未启用自动续签。可在证书页随时开启。')
    } else {
      title = text + (item ? ' · ' + (item.RepoTags?.[0] || name(item)) : '')
      const help = {
        install:
          '将更新 APT 索引，安装 ' +
          (docker ? 'docker.io' : 'nginx') +
          ' 及其依赖，启动服务并设置开机自启。请等待安装完成。',
        'install-certbot': '将更新 APT 索引，安装 Certbot 及依赖，并启用系统定时续签。',
        'enable-timer': '将启用系统 certbot.timer，自动检查本机 Certbot 管理的证书。',
        'disable-timer': '将停用系统 certbot.timer，影响本机所有依靠此定时器续签的证书，现有证书仍然有效。',
        'disable-https': '该网站将改用 HTTP。保留已签发的证书和 Certbot 续签配置。',
        'delete-image': '将移除本地镜像。正在使用的镜像不会强制删除。',
        'delete-volume': '卷内数据将永久删除，此操作无法撤销。请确认已有备份。',
        'delete-network': '将删除此网络。仍在使用的网络无法移除。',
        remove: '容器内未持久化的数据将被删除，挂载的存储卷保留。',
        delete: '将移除网站配置并重载 Nginx，站点目录、日志及证书会保留。弃用的证书请另行在 Certbot 清理。',
        reload: '将检查所有配置。校验通过后重载 Nginx。',
        test: '执行 nginx -t 检查本机所有 Nginx 配置。',
        renew: '检查证书是否进入续签期，仅在需要时执行续期。',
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
