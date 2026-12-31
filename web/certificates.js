import { esc as h, options } from './ui.js'
import { field, modal, note } from './service-dialog.js'
import { date, button, primary, danger, badge, table } from './service-table.js'

const dnsProviders = [
  ['cloudflare', 'Cloudflare'],
  ['alidns', '阿里云 DNS'],
  ['tencentcloud', '腾讯云 DNSPod'],
]
const dnsProviderName = (id) => dnsProviders.find(([value]) => value === id)?.[1] || ''

function certificateMatches(cert, domain) {
  if (!cert || cert.expires * 1000 <= Date.now() || !cert.expires) return false
  const wildcard = '*.' + domain.split('.').slice(1).join('.')
  return cert.domains.includes(domain) || cert.domains.includes(wildcard)
}

function certificatesPage(data, sites, records, site) {
  const ready = data.status.running
  const legacy = records.some((c) => c.legacy)
  const accounts = data.dnsAccounts || []
  const siteCard = site
    ? `<div class="svc-card svc-bar">
        <div><h3>${h(site.domain)}</h3>${note(site.https ? '已启用 HTTPS' : '当前使用 HTTP')}</div>
        <div class="svc-ops">${button('bind-site', site.https ? '更换网站证书' : '绑定已有证书', '', !ready)}
        ${site.https ? button('disable-https', '关闭 HTTPS', 'svc-danger', !ready) : ''}</div>
      </div>`
    : ''
  return (
    siteCard +
    table(
      '证书列表',
      ['域名', '签发方式', '到期日期', '自动续签', '绑定网站', '操作'],
      records,
      button('dns-accounts', 'DNS 账号', '', !data.supported) +
        button('refresh', '刷新') +
        primary('request', '申请证书', !data.supported),
      (c) => {
        const now = Date.now()
        const enabled = c.legacy ? data.timer : c.autoRenew
        const busy = c.busy ? badge(c.expires ? '续签中' : '签发中', false) : ''
        const failure = c.failure
          ? `<details class="svc-cert-error"><summary>${c.pendingReload ? '待重载 Nginx' : '查看失败原因'}</summary>${note(c.failure)}</details>`
          : ''
        const account = accounts.find((a) => a.id === c.dnsAccount)
        const method = c.legacy ? 'HTTP · Certbot' : c.method === 'dns' ? 'DNS 自动验证' : 'HTTP 验证'
        const bound = c.legacy
          ? c.domains
          : sites.filter((s) => s.https && s.certificate === c.id).map((s) => s.domain)
        return [
          c.domains.map((domain) => `<div>${h(domain)}</div>`).join(''),
          h(method) + (account ? note(account.name) : ''),
          date(c.expires) + (c.expires && c.expires * 1000 <= now ? note('已过期') : '') + busy + failure,
          badge(enabled ? '已开启' : '已关闭', enabled),
          bound.length
            ? bound
                .map(
                  (domain) =>
                    `<a href="/sites/certificates?domain=${encodeURIComponent(domain)}">${h(domain)}</a>`,
                )
                .join('<br>')
            : '—',
          c.legacy
            ? button('legacy-renew', '检查续签', '', !data.certbot) + danger('legacy-disable', '关闭 HTTPS')
            : button('bind', '绑定网站', '', !c.expires || c.expires * 1000 <= now) +
              button('settings', '续签设置') +
              button(
                'retry',
                c.pendingReload ? '重试部署' : c.expires ? '立即续签' : '重新申请',
                '',
                c.busy,
              ) +
              (bound.length ? '' : button('delete-cert', '删除', 'svc-danger', c.busy)),
        ]
      },
      '还没有证书。使用 DNS 自动验证可以先签发泛域名证书，再绑定网站。',
      false,
    ) +
    (!data.status.installed
      ? '<div class="svc-card svc-bar"><p>可以先通过 DNS 申请证书。绑定网站前，请到<a href="/sites/list">网站列表</a>安装 Nginx。</p></div>'
      : '') +
    (data.siteIssue ? `<div class="svc-error">${h(data.siteIssue)}</div>` : '') +
    (legacy
      ? `<div class="svc-card svc-bar"><div><h3>Certbot 定时续签</h3>${note('这里的设置作用于本机全部 Certbot 证书。')}</div>
        ${data.timer ? button('disable-timer', '关闭 Certbot 定时续签') : data.certbot ? button('enable-timer', '开启 Certbot 定时续签') : button('install-certbot', '安装 Certbot', '', !data.status.installable)}</div>`
      : '')
  )
}

export async function renderCertificates(root, api) {
  const view = document.createElement('section')
  view.className = 'svc'
  root.replaceChildren(view)
  const domain = new URLSearchParams(location.search).get('domain') || ''
  const content = document.createElement('div')
  content.className = 'svc'
  content.textContent = '正在读取证书…'
  view.append(content)
  let data, site, sites, records
  let timer,
    ticket = 0,
    message = ''

  async function refresh(status) {
    if (status !== undefined) message = status
    const id = ++ticket
    clearTimeout(timer)
    try {
      const result = await api('/api/sites/certificates')
      if (id !== ticket || !view.isConnected) return
      data = result
      sites = (data.items || []).filter((s) => s.kind && !s.formIssue)
      site = sites.find((s) => s.domain === domain)
      records = [
        ...(data.certificates || []),
        ...sites
          .filter((s) => s.https && !s.certificate)
          .map((s) => ({
            legacy: true,
            expires: s.expires,
            domains: [s.domain],
            failure: s.issue,
          })),
      ]
      const busy = records.some((c) => c.busy)
      if (!busy && message === '已提交签发任务，结果会显示在列表中。') message = ''
      content.innerHTML =
        (message ? `<div role="status" class="svc-success">${h(message)}</div>` : '') +
        certificatesPage(data, sites, records, site)
      if (busy)
        timer = setTimeout(() => {
          if (view.isConnected) refresh()
        }, 4000)
    } catch (err) {
      if (id === ticket) {
        content.innerHTML = `<div class="svc-card svc-bar"><div class="svc-error" role="alert">${h(err.message)}</div>${button('refresh', '重试')}</div>`
      }
    }
  }

  async function save(payload, status, legacy = false) {
    await api('/api/sites/' + (legacy ? 'action' : 'certificate-action'), payload)
    if (view.isConnected) await refresh(status)
  }

  function dnsAccountPicker(select, id) {
    const accounts = (data.dnsAccounts || []).map((a) => [a.id, a.name + ' · ' + dnsProviderName(a.provider)])
    select.innerHTML = options([['', '选择 DNS 账号'], ...accounts], id || accounts[0]?.[0] || '')
  }

  function editDNS(account, afterSave) {
    const editing = !!account
    const form = modal(
      view,
      editing ? '编辑 DNS 账号' : '添加 DNS 账号',
      `${field('名称', 'name', '例如 我的 Cloudflare', account?.name, 'required maxlength="60"')}
      <label>DNS 服务商<select name="provider" ${editing ? 'disabled' : ''}>${options(dnsProviders, account?.provider)}</select></label>
      <div class="svc-cert-fields" data-credentials></div>`,
      '保存账号',
      async (fields) => {
        await save({ op: 'save-dns', id: account?.id, ...fields }, 'DNS 账号已保存')
        afterSave(fields.name.trim())
      },
    )
    const provider = form.elements.provider
    const secrets = form.querySelector('[data-credentials]')
    function update() {
      const placeholder = editing ? '留空保留已保存的凭据' : ''
      const secretField = (label, key) =>
        field(
          label,
          key,
          placeholder,
          '',
          `type="password" maxlength="512" ${editing ? '' : 'required'} autocomplete="new-password"`,
        )
      if (provider.value === 'cloudflare') {
        secrets.innerHTML =
          secretField('API Token', 'secret') + note('令牌需对相应域名拥有 Zone:Read 和 DNS:Edit 权限。')
      } else if (provider.value === 'alidns') {
        secrets.innerHTML =
          secretField('AccessKey ID', 'key') +
          secretField('AccessKey Secret', 'secret') +
          note('使用有权查询域名、添加和删除 TXT 记录的阿里云 RAM 凭据。')
      } else {
        secrets.innerHTML =
          secretField('SecretId', 'key') +
          secretField('SecretKey', 'secret') +
          note('使用有权查询域名、添加和删除 DNSPod TXT 记录的腾讯云 API 密钥。')
      }
    }
    provider.onchange = update
    update()
  }

  function manageDNS() {
    const accounts = data.dnsAccounts || []
    const menu = modal(
      view,
      'DNS 账号',
      (accounts.length
        ? accounts
            .map(
              (a, i) => `<div class="svc-between svc-dns-account" data-account="${i}">
        <div><b>${h(a.name)}</b>${note(dnsProviderName(a.provider))}</div>
        <div class="svc-ops"><button class="svc-link" type="button" data-dns="edit">编辑</button>
        <button class="svc-link svc-cert-danger" type="button" data-dns="delete">删除</button></div></div>`,
            )
            .join('')
        : note('添加域名所在的 DNS 服务商账号，申请和续签时会自动处理验证记录。')) +
        '<div><button type="button" class="svc-btn svc-primary" data-dns="add">添加 DNS 账号</button></div>',
    )
    menu.onclick = (event) => {
      const btn = event.target.closest('[data-dns]')
      if (!btn) return
      const account = accounts[btn.closest('[data-account]')?.dataset.account]
      menu.closest('dialog').close()
      if (btn.dataset.dns === 'delete') {
        modal(
          view,
          '删除 DNS 账号',
          `<p>确定删除「${h(account.name)}」？</p>`,
          '删除',
          async () => {
            await save({ op: 'delete-dns', id: account.id }, 'DNS 账号已删除')
            manageDNS()
          },
          true,
        )
      } else {
        editDNS(account, manageDNS)
      }
    }
  }

  function requestCertificate() {
    const form = modal(
      view,
      '申请 Let’s Encrypt 证书',
      `<label>域名<textarea name="domains" rows="3" placeholder="example.com&#10;*.example.com" required>${h(site?.domain || '')}</textarea></label>
      <label>验证方式<select name="method"><option value="dns">DNS 自动验证</option><option value="http">HTTP 验证</option></select></label>
      <div class="svc-cert-fields" data-dns-fields>
        <div class="svc-between"><label>DNS 账号<select name="dnsAccount" required></select></label>
        <button class="svc-link" type="button" data-add-account>添加 DNS 账号</button></div>
        ${note('支持多个域名和泛域名。DNS 验证无需网站或公网 80 端口。')}
      </div>
      <div data-http-fields hidden>${note('每个域名都需有受管网站、解析到本机，并允许公网访问 80 端口。')}</div>
      <label class="svc-check"><input type="checkbox" name="autoRenew" checked>到期前自动续签</label>
      <p class="svc-muted">提交即表示同意 <a href="https://letsencrypt.org/repository/" target="_blank" rel="noopener noreferrer">Let’s Encrypt 服务条款</a>。</p>`,
      '提交申请',
      (fields) =>
        save(
          { op: 'request', ...fields, agree: true, autoRenew: !!fields.autoRenew },
          '已提交签发任务，结果会显示在列表中。',
        ),
    )
    const select = form.elements.dnsAccount
    dnsAccountPicker(select)
    form.querySelector('[data-add-account]').onclick = () =>
      editDNS(undefined, (name) =>
        dnsAccountPicker(select, data.dnsAccounts?.find((a) => a.name === name)?.id),
      )
    form.elements.method.onchange = () => {
      const dns = form.elements.method.value === 'dns'
      form.querySelector('[data-dns-fields]').hidden = !dns
      form.querySelector('[data-http-fields]').hidden = dns
      select.disabled = !dns
    }
  }

  function bindCertificate(cert) {
    const candidates = cert
      ? sites.filter((s) => certificateMatches(cert, s.domain) && s.certificate !== cert.id)
      : records.filter((c) => !c.legacy && certificateMatches(c, site.domain) && c.id !== site.certificate)
    if (!candidates.length || !data.status.running) {
      const tip = !data.status.running
        ? '请先在<a href="/sites/list">网站列表</a>启动 Nginx。'
        : cert
          ? '请先在<a href="/sites/list">网站列表</a>创建一个由此证书覆盖的网站。'
          : '请先申请一张覆盖此域名的证书。'
      modal(view, '绑定网站证书', `<p>${tip}</p>`)
      return
    }
    const items = cert
      ? candidates.map((s) => [s.domain, s.domain])
      : candidates.map((c) => [c.id, c.domains.join('、') + ' · ' + date(c.expires) + ' 到期'])
    modal(
      view,
      '绑定网站证书',
      `<label>${cert ? '网站' : '证书'}<select name="target">${options(items, site?.domain)}</select></label>
      <p>保存后网站会启用 HTTPS 并将 HTTP 请求跳转到 HTTPS。</p>`,
      '绑定证书',
      ({ target }) =>
        save({ op: 'bind', id: cert?.id || target, domain: cert ? target : site.domain }, '已启用网站 HTTPS'),
    )
  }

  content.onclick = (event) => {
    const btn = event.target.closest('[data-op]')
    if (!btn || btn.disabled) return
    const op = btn.dataset.op
    if (op === 'refresh') return refresh('')
    if (op === 'dns-accounts') return manageDNS()
    if (op === 'request') return requestCertificate()
    const cert = records[btn.closest('[data-row]')?.dataset.row]
    if (op === 'bind' || op === 'bind-site') return bindCertificate(cert)
    if (op === 'settings') {
      const form = modal(
        view,
        '续签设置',
        (cert.method === 'dns' ? '<label>DNS 账号<select required name="dnsAccount"></select></label>' : '') +
          `<label class="svc-check"><input type="checkbox" name="autoRenew" ${cert.autoRenew ? 'checked' : ''}>到期前自动续签</label>` +
          (cert.lastAttempt
            ? note('最近尝试 ' + new Date(cert.lastAttempt * 1000).toLocaleString('zh-CN', { hour12: false }))
            : ''),
        '保存设置',
        (fields) => save({ op, id: cert.id, ...fields, autoRenew: !!fields.autoRenew }, '续签设置已保存'),
      )
      if (form.elements.dnsAccount) dnsAccountPicker(form.elements.dnsAccount, cert.dnsAccount)
      return
    }
    if (op === 'retry' || op === 'delete-cert') {
      const deleting = op === 'delete-cert'
      modal(
        view,
        btn.textContent,
        `<p>${deleting ? '确定删除' : '确定提交'}「${h(cert.domains.join('、'))}」${deleting ? '的证书' : '的任务'}？</p>`,
        btn.textContent,
        () =>
          save(
            { op: deleting ? 'delete' : 'retry', id: cert.id },
            deleting ? '证书已删除' : '已提交签发任务，结果会显示在列表中。',
          ),
        deleting,
      )
      return
    }
    const legacyOp = { 'legacy-renew': 'renew', 'legacy-disable': 'disable-https' }[op] || op
    const help = {
      renew: '检查证书是否需要续签，在续签窗口内自动更新。',
      'disable-https': '该网站将改用 HTTP。证书会保留。',
      'install-certbot': '将从系统软件源安装 Certbot 并启用 Certbot 定时续签。',
      'enable-timer': '开启本机 Certbot 证书的定时续签。',
      'disable-timer': '关闭定时续签会影响本机所有使用 Certbot 定时器的证书。',
    }[legacyOp]
    modal(
      view,
      btn.textContent,
      `<p>${h(help)}</p>`,
      '确认',
      () =>
        save(
          { op: legacyOp, domain: cert?.domains[0] || site?.domain },
          legacyOp === 'renew' ? '已完成续签检查' : '设置已保存',
          true,
        ),
      legacyOp === 'disable-https' || legacyOp === 'disable-timer',
    )
  }
  await refresh()
}
