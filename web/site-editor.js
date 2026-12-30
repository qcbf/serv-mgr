import { $, $$, esc as h, icon, confirmAction } from './ui.js'
import { field, modal, note, options } from './service-dialog.js'
import { editorTools } from './text-editor.js'

export function siteRules(site) {
  return site?.proxies || (site?.kind === 'proxy' ? [{ path: '/', target: site.target }] : [])
}

function currentDomainSuffix(hostname = globalThis.location?.hostname || '') {
  const host = String(hostname)
    .trim()
    .toLowerCase()
    .replace(/^\.+|\.+$/g, '')
  if (!host || host === 'localhost' || host.includes(':') || /^\d+(?:\.\d+){3}$/.test(host)) return ''
  const labels = host.split('.')
  return labels.length >= 3 && labels.every((label) => /^[a-z0-9-]+$/.test(label))
    ? labels.slice(1).join('.')
    : ''
}

export function completeSiteDomain(value, hostname = globalThis.location?.hostname || '') {
  const domain = String(value ?? '')
    .trim()
    .toLowerCase()
    .replace(/\.+$/, '')
  const suffix = currentDomainSuffix(hostname)
  return domain && !domain.includes('.') && suffix ? domain + '.' + suffix : domain
}

const check = (name, label, checked) =>
  `<label class="svc-check"><input type="checkbox" name="${name}" ${checked ? 'checked' : ''}>${label}</label>`

const hostOptions = [
  ['', '网站域名 · $host'],
  ['$http_host', '原始 Host（含端口）'],
  ['$proxy_host', '上游地址 · $proxy_host'],
  ['custom', '自定义'],
]

function splitUpstreamTarget(target) {
  const value = String(target || '').trim()
  if (!value) return { address: '127.0.0.1', port: '', protocol: 'http:', path: '' }
  let url = value
  if (/^\d+(?:\/|$)/.test(url)) url = 'http://127.0.0.1:' + url
  else if (!url.includes('://')) url = 'http://' + url
  try {
    const parsed = new URL(url)
    const hostname = parsed.hostname || '127.0.0.1'
    return {
      address: hostname.includes(':') && !hostname.startsWith('[') ? '[' + hostname + ']' : hostname,
      port: parsed.port,
      protocol: parsed.protocol,
      path: parsed.pathname === '/' ? '' : parsed.pathname,
    }
  } catch {
    return { address: value, port: '', protocol: 'http:', path: '' }
  }
}

function looksLikeUpstreamTarget(value) {
  return (
    value.includes('://') ||
    value.includes('/') ||
    value.startsWith('[') ||
    /^\d+(?::\d+)?$/.test(value) ||
    /^[^\s:]+:\d+(?:\/|$)/.test(value)
  )
}

function upstreamTarget(row) {
  const address = $('[name=upstream]', row).value.trim()
  const port = $('[name=upstreamPort]', row).value.trim()
  const protocol = $('[name=upstreamProtocol]', row).value || 'http:'
  const path = $('[name=upstreamPath]', row).value
  if (!address && !port) return ''
  if (!port && looksLikeUpstreamTarget(address)) return address
  const explicit = address.includes('://') ? splitUpstreamTarget(address) : null
  const host = explicit?.address || address || '127.0.0.1'
  const scheme = (explicit?.protocol || protocol).replace(/:$/, '') || 'http'
  const targetPath = explicit?.path || path
  return scheme + '://' + host + (port || explicit?.port ? ':' + (port || explicit.port) : '') + targetPath
}

function ruleFields(rule) {
  const host = rule.host === '$host' ? '' : rule.host || ''
  const custom = host && !hostOptions.some(([key]) => key === host && key !== 'custom')
  const upstream = splitUpstreamTarget(rule.target)
  const portAttrs = rule.target
    ? 'type="number" min="1" max="65535" inputmode="numeric"'
    : 'required type="number" min="1" max="65535" inputmode="numeric"'
  return `<div class="site-route-head">
    ${field('代理路径', 'path', '/api/', rule.path)}
    ${icon('arrow-right', 16)}
    <div class="upstream-fields">
      ${field('上游地址', 'upstream', '127.0.0.1', upstream.address, 'required')}
      ${field('端口', 'upstreamPort', '8080', upstream.port, portAttrs)}
    </div>
    <button type="button" class="bare" title="删除规则" aria-label="删除规则" data-remove>${icon('trash-2', 16)}</button>
  </div>
  <input type="hidden" name="upstreamProtocol" value="${h(upstream.protocol)}">
  <input type="hidden" name="upstreamPath" value="${h(upstream.path)}">
  <label data-container hidden>从运行中的容器选择<select><option value="">手动填写</option></select></label>
  <div class="site-route-mode">
    ${check('stripPrefix', '去掉代理路径', rule.stripPrefix)}
    <span class="svc-muted" data-example></span>
  </div>
  <details><summary>Host、WebSocket 与超时</summary>
    <div class="svc-split">
      <label>发送的 Host<select name="host">${options(hostOptions, custom ? 'custom' : host)}</select></label>
      ${field('连接上游超时（秒）', 'connectTimeout', '继承 Nginx 设置', rule.connectTimeout || '', 'type="number" min="1" max="86400"')}
      ${field('读取响应超时（秒）', 'readTimeout', '继承 Nginx 设置', rule.readTimeout || rule.timeout || '', 'type="number" min="1" max="86400"')}
      ${field('发送请求超时（秒）', 'sendTimeout', '继承 Nginx 设置', rule.sendTimeout || rule.timeout || '', 'type="number" min="1" max="86400"')}
    </div>
    ${field('自定义 Host', 'customHost', 'api.example.com', custom ? host : '')}
    <div class="svc-ops">
      ${check('websocket', 'WebSocket', !rule.noWebSocket)}
      ${check('noBuffer', '关闭响应缓冲（适合 SSE）', rule.noBuffer)}
      ${check('noRequestBuffer', '关闭上传缓冲（流式请求）', rule.noRequestBuffer)}
    </div>
  </details>`
}

async function containerPorts(api) {
  const ports = []
  const { items } = await api('/api/docker/containers')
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
      const name = item.Names?.[0]?.replace(/^\//, '') || item.Name || item.Id
      ports.push(['http://' + addr, name + ' · ' + addr + ' → ' + p.PrivatePort])
    }
  }
  return ports
}

function ruleValues(row) {
  const get = (key) => $('[name=' + key + ']', row)
  const host = get('host').value
  return {
    path: get('path').value.trim(),
    target: upstreamTarget(row),
    stripPrefix: !get('stripPrefix').disabled && get('stripPrefix').checked,
    host: host === 'custom' ? get('customHost').value.trim() : host,
    readTimeout: Number(get('readTimeout').value),
    sendTimeout: Number(get('sendTimeout').value),
    connectTimeout: Number(get('connectTimeout').value),
    noRequestBuffer: get('noRequestBuffer').checked,
    noWebSocket: !get('websocket').checked,
    noBuffer: get('noBuffer').checked,
  }
}

const directory = (value) => (value.endsWith('/') ? value : value + '/')

function showExample(row) {
  const path = directory($('[name=path]', row).value.trim())
  let target = upstreamTarget(row)
  if (/^\d+(\/|$)/.test(target)) target = '127.0.0.1:' + target
  if (target && !target.includes('://')) target = 'http://' + target
  const replace = /^https?:\/\/[^/]+\/.+/.test(target)
  const strip = $('[name=stripPrefix]', row)
  strip.disabled = replace || (path === '/' && !strip.defaultChecked)
  strip.parentElement.lastChild.textContent = path === '/' ? '上游地址保留末尾 /' : '去掉代理路径'
  strip.parentElement.hidden = strip.disabled
  const sample = $('[data-example]', row)
  if (!target) {
    sample.textContent = '可填本机端口。上游带子路径时会替换代理路径。'
    return
  }
  const base = replace ? directory(target) : target.replace(/\/$/, '') + (strip.checked ? '/' : path)
  sample.textContent = (replace ? '替换路径 · ' : '') + path + 'users → ' + base + 'users'
}

function siteFields(s) {
  const suffix = currentDomainSuffix()
  return `<div class="site-fields">
    ${s?.custom ? '<div class="notice">文件含手写配置。表单会读取可识别的参数，未列出的指令继续保留。请预览合并结果，冲突时不会覆盖原文。</div>' : ''}
    <div class="svc-split">
      ${field('域名', 'domain', 'example.com', s?.domain, s ? 'readonly' : 'required')}
      <label>网站类型<select name="kind">${options(
        [
          ['static', '静态网站'],
          ['proxy', '反向代理'],
          ['redirect', '重定向'],
        ],
        s?.kind,
      )}</select></label>
    </div>
    ${!s && suffix ? note('只填写一级名称时会自动补全为 名称.' + suffix) : ''}
    <fieldset data-static>
      ${field('网站目录', 'target', '/var/www/example.com', s?.kind === 'static' ? s.target : '')}
      ${note('自动创建目录，保存后可从网站列表点击目录上传文件。')}
      ${field('默认首页（按顺序查找，用空格分隔）', 'index', 'index.html index.htm', s?.index, '')}
      ${check('spa', '单页应用（找不到路径时返回第一个首页）', s?.spa)}
      <details><summary>静态资源缓存与目录列表</summary>
        ${field('浏览器缓存时间（分钟）', 'cacheMinutes', '留空继承，最长 1 年', s?.cacheMinutes || '', 'type="number" min="1" max="525600"')}
        ${check('autoIndex', '无首页时列出目录内容（访客可见文件名）', s?.autoIndex)}
      </details>
    </fieldset>
    <fieldset data-redirect>
      ${field('跳转地址', 'destination', 'https://example.com/docs/', s?.kind === 'redirect' ? s.target : '')}
      <label>重定向状态码<select name="redirectCode">${options(
        [
          ['301', '301 · 永久重定向'],
          ['302', '302 · 临时重定向'],
          ['307', '307 · 临时，保留请求方法'],
          ['308', '308 · 永久，保留请求方法'],
        ],
        String(s?.redirectCode),
      )}</select></label>
      ${check('keepURI', '追加原请求路径和查询参数', s?.keepURI ?? true)}
      <div class="svc-muted" data-destination></div>
    </fieldset>
    <fieldset data-proxies>
      <div class="svc-between"><b>反向代理</b><div class="svc-ops"><button type="button" class="svc-link" data-test-proxy>测试连接</button><button type="button" class="svc-link" data-add>${icon('plus', 15)}添加规则</button></div></div>
      <div class="svc-muted" data-help></div>
      <div class="svc-muted" data-proxy-test role="status" aria-live="polite"></div>
      <div data-rules></div>
    </fieldset>
    <details class="site-options"><summary>请求限制、连接、压缩与日志</summary>
      <div class="svc-split">
      ${field('请求体上限（MiB）', 'maxBodyMB', '留空继承 Nginx 设置，0 不限制', s?.maxBodyMB ?? '', 'type="number" min="0" max="1048576"')}
      ${field('接收请求体超时（秒）', 'bodyTimeout', '留空继承', s?.bodyTimeout || '', 'type="number" min="1" max="86400"')}
      ${field('长连接空闲时间（秒）', 'keepalive', '留空继承，0 关闭', s?.keepalive ?? '', 'type="number" min="0" max="86400"')}
      <label>Gzip 压缩<select name="compression">${options(
        [
          ['', '继承全局'],
          ['on', '开启'],
          ['off', '关闭'],
        ],
        s?.gzip ? 'on' : s?.gzipOff ? 'off' : '',
      )}</select></label>
      </div>
      <div class="svc-ops">
        ${check('ipv6', '监听 IPv6', s?.ipv6)}
        ${check('hideVersion', '隐藏 Nginx 版本', s?.hideVersion)}
        ${check('accessLog', '记录访问日志', !s?.noAccessLog)}
      </div>
    </details>
    ${note('保存时检查 Nginx 配置，校验或重载失败时自动回滚。')}
  </div>`
}

export function editSite(view, site, api, save) {
  const form = modal(view, site ? '编辑网站' : '创建网站', siteFields(site), '保存并重载', () =>
    save(values()),
  )
  const { domain, kind, target, destination, keepURI } = form.elements
  const rows = $('[data-rules]', form)
  const add = $('[data-add]', form)
  const testProxy = $('[data-test-proxy]', form)
  const proxyTest = $('[data-proxy-test]', form)
  let ports,
    rootRule,
    last = ''

  function values() {
    const fields = form.elements
    const redirect = kind.value === 'redirect'
    const completedDomain = completeSiteDomain(domain.value)
    if (completedDomain !== domain.value.trim()) {
      domain.value = completedDomain
      update()
    }
    return {
      domain: completedDomain,
      kind: kind.value,
      revision: site?.revision,
      target: redirect ? destination.value : kind.value === 'static' ? target.value : '',
      index: fields.index.value,
      spa: fields.spa.checked,
      maxBodyMB: fields.maxBodyMB.value === '' ? null : Number(fields.maxBodyMB.value),
      gzip: fields.compression.value === 'on',
      gzipOff: fields.compression.value === 'off',
      ipv6: fields.ipv6.checked,
      hideVersion: fields.hideVersion.checked,
      bodyTimeout: Number(fields.bodyTimeout.value),
      keepalive: fields.keepalive.value === '' ? null : Number(fields.keepalive.value),
      cacheMinutes: Number(fields.cacheMinutes.value),
      autoIndex: fields.autoIndex.checked,
      noAccessLog: !fields.accessLog.checked,
      redirectCode: Number(fields.redirectCode.value),
      keepURI: keepURI.checked,
      proxies: redirect ? [] : [...rows.children].map(ruleValues),
    }
  }

  function addRule(rule) {
    const row = document.createElement('div')
    row.className = 'site-route'
    row.innerHTML = ruleFields(rule)
    rows.append(row)
    const input = $('[name=upstream]', row)
    const port = $('[name=upstreamPort]', row)
    const protocol = $('[name=upstreamProtocol]', row)
    const path = $('[name=upstreamPath]', row)
    const selector = $('[data-container] select', row)
    ports ??= containerPorts(api).catch(() => [])
    ports.then((items) => {
      if (!items.length) return
      for (const [addr, label] of items) selector.add(new Option(label, addr))
      selector.parentElement.hidden = false
    })
    selector.onchange = () => {
      if (selector.value) {
        const parsed = splitUpstreamTarget(selector.value)
        input.value = parsed.address
        port.value = parsed.port
        protocol.value = parsed.protocol
        path.value = parsed.path
      }
      showExample(row)
    }
    const updatePortRequirement = () => {
      if (port.dataset.requirePort === 'true') port.required = !looksLikeUpstreamTarget(input.value.trim())
    }
    port.dataset.requirePort = String(!rule.target)
    input.oninput = () => {
      selector.value = ''
      updatePortRequirement()
    }
    port.oninput = input.oninput
    updatePortRequirement()
    $('[data-remove]', row).onclick = () => {
      row.remove()
      update()
    }
    const host = $('[name=host]', row)
    const custom = $('[name=customHost]', row)
    host.onchange = () => {
      custom.disabled = custom.parentElement.hidden = host.value !== 'custom'
      if (!custom.disabled) $('details', row).open = true
    }
    host.onchange()
    row.oninput = () => showExample(row)
    showExample(row)
    return row
  }

  function update() {
    const proxy = kind.value === 'proxy'
    const redirect = kind.value === 'redirect'
    for (const [key, hide] of [
      ['static', kind.value !== 'static'],
      ['redirect', !redirect],
      ['proxies', redirect],
    ]) {
      const section = $('[data-' + key + ']', form)
      section.disabled = section.hidden = hide
    }
    if (!target.value || target.value === last) {
      last = domain.value.trim() ? '/var/www/' + domain.value.trim().toLowerCase() : ''
      target.value = last
    }
    if (proxy && !rows.children.length) addRule({ path: '/' })
    for (const btn of $$('[data-remove]', rows)) btn.hidden = proxy && rows.children.length === 1
    add.hidden = rows.children.length >= 32
    $('[data-help]', form).textContent = proxy
      ? '按最长路径匹配。没有 / 规则时，未匹配的请求返回 404。'
      : '例如把 /api/ 交给后端，其他路径继续使用静态文件。'
    const url = destination.value.trim() || destination.placeholder
    $('[data-destination]', form).textContent =
      '/news?id=1 → ' + (keepURI.checked ? url.replace(/\/$/, '') + '/news?id=1' : url)
  }

  testProxy.onclick = async () => {
    const rules = [...rows.children]
      .map((row) => ({ row, target: upstreamTarget(row) }))
      .filter((item) => item.target)
    if (!rules.length) {
      proxyTest.textContent = '请先填写上游地址和端口。'
      return
    }
    testProxy.disabled = true
    proxyTest.textContent = '正在测试…'
    const results = []
    try {
      for (const { row, target } of rules) {
        const path = $('[name=path]', row).value.trim() || '/'
        try {
          const result = await api('/api/sites/action', {
            op: 'test-upstream',
            domain: completeSiteDomain(domain.value),
            path,
            target,
          })
          results.push(
            path +
              ' · ' +
              (result.reachable ? '连接成功' : '连接失败') +
              (result.status ? ' · HTTP ' + result.status : ''),
          )
        } catch (err) {
          results.push(path + ' · ' + err.message)
        }
      }
      proxyTest.textContent = results.join('；')
    } finally {
      testProxy.disabled = false
    }
  }

  for (const rule of siteRules(site)) addRule(rule)
  add.onclick = () => {
    const row = addRule({ path: '' })
    update()
    $('[name=path]', row).focus()
  }
  // Keep the root rule while trying different site types. Static websites
  // own /, but can still use all the more specific proxy paths.
  kind.onchange = () => {
    if (kind.value === 'static' && !rootRule) {
      rootRule = [...rows.children].find((row) => $('[name=path]', row).value.trim() === '/')
      rootRule?.remove()
    } else if (kind.value === 'proxy' && rootRule) {
      rows.prepend(rootRule)
      rootRule = null
    }
    update()
  }
  domain.oninput = destination.oninput = keepURI.onchange = update
  domain.onblur = () => {
    const completed = completeSiteDomain(domain.value)
    if (completed !== domain.value.trim()) {
      domain.value = completed
      update()
    }
  }
  update()

  const preview = document.createElement('button')
  preview.type = 'button'
  preview.textContent = '预览配置'
  $('.svc-footer', form).prepend(preview)
  preview.onclick = async () => {
    const completed = completeSiteDomain(domain.value)
    if (completed !== domain.value.trim()) {
      domain.value = completed
      update()
    }
    if (!form.reportValidity()) return
    const error = $('.svc-error', form)
    error.hidden = true
    preview.disabled = true
    try {
      const { content } = await api('/api/sites/action', { op: 'preview', ...values() })
      if (form.isConnected)
        modal(view, 'Nginx 配置预览 · 未写入', `<pre class="svc-log" tabindex="0">${h(content)}</pre>`)
    } catch (err) {
      error.textContent = err.message
      error.hidden = false
      error.scrollIntoView({ block: 'nearest' })
    } finally {
      preview.disabled = false
    }
  }
}

const globalFields = {
  worker_processes: ['工作进程数', 'auto'],
  worker_connections: ['每进程最大连接数', '1024'],
  client_max_body_size: ['请求体上限', '32m，0 不限制'],
  keepalive_timeout: ['长连接空闲时间', '65s'],
  client_body_timeout: ['接收请求体超时', '60s'],
  send_timeout: ['发送响应超时', '60s'],
  gzip: ['Gzip 压缩'],
  sendfile: ['Sendfile 文件传输'],
  server_tokens: ['显示 Nginx 版本'],
}

async function globalForm(view, api, content, apply) {
  const preview = (directives) => api('/api/sites/action', { op: 'preview-global', content, directives })
  const { fields } = await preview()
  if (!view.isConnected) return
  const inputs = Object.entries(fields).map(([key, value]) => {
    const [title, hint] = globalFields[key]
    if (hint) return field(title, key, hint, value, '')
    const modes = [
      ['', '未指定'],
      ['on', '开启'],
      ['off', '关闭'],
    ]
    if (key === 'server_tokens') modes.push(['build', '显示构建名称'])
    if (!modes.some(([id]) => id === value)) modes.push([value, value])
    return `<label>${title}<select name="${key}">${options(modes, value)}</select></label>`
  })
  modal(
    view,
    '全局常用参数',
    note('只读取主文件内显式设置的值，不展开 include。清空字段可移除该项。应用到正文后请检查并保存。') +
      '<div class="svc-split">' +
      inputs.join('') +
      '</div>',
    '应用到正文',
    async (directives) => {
      const result = await preview(directives)
      apply(result.content)
    },
  )
}

export async function editConfig(view, site, api, refresh, scope) {
  const domain = site?.domain
  const main = scope === 'main'
  const title = main ? '全局配置 · Nginx' : scope ? '默认站点 · Nginx' : '配置文件 · ' + domain
  let current
  const form = modal(
    view,
    title,
    `
    <div class="site-config-tools svc-between">
      <code data-filename>正在读取…</code>
      <div class="svc-ops" hidden>
        <button type="button" class="svc-link" data-download>下载</button>
        <button type="button" class="svc-link" data-reset>撤销修改</button>
        ${main ? '<button type="button" class="svc-link" data-common>常用参数</button>' : ''}
        <button type="button" class="svc-link" data-restore ${scope ? 'hidden' : ''}>恢复表单配置</button>
      </div>
    </div>
    <div class="site-code" hidden>
      <pre aria-hidden="true"></pre>
      <textarea name="content" aria-label="${h(title)}" wrap="off" spellcheck="false" autocapitalize="off" required></textarea>
    </div>
    <div data-state role="status"></div>
    ${note((scope ? '' : '首行面板标记自动保留。') + 'Ctrl / ⌘ + S 保存，检查或重载失败会回滚。')}
    `,
    scope ? '校验并保存' : '保存并重载',
    async ({ content }) => {
      editor.readOnly = true
      try {
        const result = await api('/api/sites/action', {
          op: scope ? 'save-global' : 'save-config',
          scope,
          domain,
          revision: current.revision,
          content,
        })
        await refresh(
          result.reloaded === false ? '已校验并保存配置，Nginx 尚未启动' : '已保存配置并重载 Nginx',
        )
      } finally {
        editor.readOnly = false
      }
    },
  )
  const dialog = form.closest('dialog')
  const run = $('[type=submit]', form)
  const editor = $('textarea', form)
  const lines = $('pre', form)
  const reset = $('[data-reset]', form)
  const restore = $('[data-restore]', form)
  run.disabled = true
  try {
    current = await api(
      scope ? '/api/sites/global?scope=' + scope : '/api/sites/config?' + new URLSearchParams({ domain }),
    )
    if (!current.path) throw Error('无法获取 Nginx 配置，请重新检测服务')
    current.content = current.content.replaceAll('\r\n', '\n')
  } catch (err) {
    $('[data-filename]', form).textContent = '无法读取配置'
    const error = $('.svc-error', form)
    error.hidden = false
    error.textContent = err.message
    return
  }
  if (!form.isConnected) return
  $('[data-filename]', form).textContent = current.path
  $('.site-config-tools .svc-ops', form).hidden = $('.site-code', form).hidden = false
  editorTools(form, editor, scope ? 1 : 2)
  const dirty = () => editor.value !== current.content
  function update() {
    const generated = editor.value === current.generated
    const state = $('[data-state]', form)
    state.textContent = main
      ? '修改主配置会影响所有网站。运行中的 Nginx 将自动重载。'
      : scope
        ? '此文件用于默认站点。请核对 listen 的 default_server 和主配置中的 include。'
        : generated
          ? dirty()
            ? '保存后将恢复表单管理，当前自定义配置会被替换。'
            : '当前由表单管理。手写内容会在后续表单编辑中保留。'
          : '表单可合并常见修改。请保留域名、证书验证路径和网站主体结构。'
    reset.disabled = run.disabled = !dirty()
    restore.disabled = generated
    const count = editor.value.split('\n').length
    if (lines.dataset.count !== String(count)) {
      lines.dataset.count = count
      lines.textContent = Array.from({ length: count }, (_, i) => i + (scope ? 1 : 2)).join('\n')
    }
    lines.scrollTop = editor.scrollTop
  }
  function setValue(value) {
    editor.value = value
    editor.setSelectionRange(0, 0)
    editor.scrollTop = editor.scrollLeft = 0
    $('.svc-error', form).hidden = true
    editor.dispatchEvent(new Event('input'))
    editor.focus({ preventScroll: true })
  }
  editor.oninput = update
  editor.onscroll = () => {
    lines.scrollTop = editor.scrollTop
  }
  reset.onclick = () => setValue(current.content)
  if (main) {
    const common = $('[data-common]', form)
    common.onclick = async () => {
      common.disabled = editor.readOnly = true
      const error = $('.svc-error', form)
      error.hidden = true
      try {
        await globalForm(view, api, editor.value, setValue)
      } catch (err) {
        error.hidden = false
        error.textContent = err.message
      } finally {
        common.disabled = editor.readOnly = false
      }
    }
  }
  restore.onclick = () => setValue(current.generated)
  $('[data-download]', form).onclick = () => {
    const link = document.createElement('a')
    link.href = URL.createObjectURL(new Blob([editor.value], { type: 'text/plain' }))
    link.download = scope ? current.path.split('/').at(-1) : domain + '.conf'
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  }
  const close = async (e) => {
    e.preventDefault()
    if (editor.readOnly) return
    if (!dirty() || (await confirmAction('放弃修改', '配置文件有未保存的修改，确定关闭吗？', '放弃修改')))
      dialog.close()
  }
  dialog.oncancel = $('.svc-x', form).onclick = $('[data-dismiss]', form).onclick = close
  setValue(current.content)
}
