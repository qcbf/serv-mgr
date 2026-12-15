import { icon, toast, confirmAction } from './ui.js'
import { html, action, status, head, card, field, submit, note, selectOptions } from './system-ui.js'

const modes = { both: '密码或密钥', key: '仅密钥', password: '仅密码' }
const roots = { yes: '跟随全局方式', 'prohibit-password': '仅允许密钥', no: '禁止 root 登录' }
function modeOf(c) {
  const method = c.authenticationmethods
  if (method && method !== 'any') {
    if (method === 'publickey') return 'key'
    if (method === 'password') return 'password'
    if (['password publickey', 'publickey password'].includes(method)) return 'both'
    return ''
  }
  if (c.kbdinteractiveauthentication === 'yes') return ''
  return c.passwordauthentication === 'yes'
    ? c.pubkeyauthentication === 'yes'
      ? 'both'
      : 'password'
    : c.pubkeyauthentication === 'yes'
      ? 'key'
      : ''
}

function choices(name, vals, current) {
  const opts = Object.entries(vals).map(
    ([v, text]) => `<option value="${v}" ${v === current ? 'selected' : ''}>${text}</option>`,
  )
  if (!current) opts.unshift('<option value="">沿用现有规则</option>')
  return `<select name="${name}">${opts.join('')}</select>`
}
function keyPanel(d) {
  const user = html(d.user)
  const tools =
    d.keysError || !d.user
      ? ''
      : `<div class="sys-tools">${action('new-key', icon('plus', 15) + '生成密钥', 'primary')}${action('import-key', icon('upload', 15) + '导入公钥')}</div>`
  const entries = (d.keys || []).map(
    (k, i) => `<div class="sys-key">
    <div><b>${html(k.comment || k.type)}</b> <span class="muted">${html(k.comment ? k.type : '')}</span>
      <div class="sys-mono">${html(k.fingerprint)}</div></div>
      <div class="sys-tools">${action('copy-key', '复制公钥', 'sys-link', `data-i="${i}"`)}${action('key-remove', '移除', 'sys-link danger', `data-i="${i}"`)}</div>
    </div>`,
  )
  return card(
    head('key-round', '授权密钥', tools),
    `<div class="sys-tools"><label>账户 <select id="ssh-user">${selectOptions(d.users || [], d.user)}</select></label>
      <a href="/system/host?user=${encodeURIComponent(d.user || '')}#password">修改系统密码</a></div>
      ${
        d.keysError
          ? note(html(d.keysError))
          : d.user
            ? `${note(`公钥保存到 <code>${html(d.keysPath)}</code>`)}
      ${entries.length ? entries.join('') : `<div class="sys-no-keys">${user} 尚未添加公钥。已有密钥可直接导入 <code>.pub</code> 文件。</div>`}
      ${note('换用密钥时，先允许密码或密钥登录，再用新窗口测试密钥，成功后可切换到仅密钥。')}`
            : note('未找到可登录的系统账户。')
      }`,
  )
}
function connection(d, identity = '') {
  const port = Number(d.config.port?.split(',')[0]) || 22
  const address = location.hostname.replace(/^\[|\]$/g, '')
  const host = /^[a-zA-Z0-9.:-]+$/.test(address) ? address : '服务器地址'
  return `ssh ${identity ? '-i ' + identity + ' ' : ''}-p ${port} ${d.user || 'root'}@${host}`
}

export function ssh(d) {
  const c = d.config
  const entries = {
    port: '监听端口',
    listenaddress: '监听地址',
    pubkeyauthentication: '公钥登录',
    passwordauthentication: '密码登录',
    permitrootlogin: 'root 登录',
    authenticationmethods: '认证规则',
    kbdinteractiveauthentication: '交互式认证',
    authorizedkeysfile: '授权公钥路径',
    maxauthtries: '认证重试上限',
    logingracetime: '认证等待时间（秒）',
  }
  const tools = `<div class="sys-tools">${status(d.active)}${action('validate', '测试配置')}${d.active ? action('reload', '重载配置') : action('start', '启动服务', 'primary')}</div>`
  const info = card(
    head('terminal', html(d.unit), tools),
    d.error
      ? `<pre>${html(d.error)}</pre>`
      : `
    <div class="sys-tools"><span class="muted">连接示例</span><code class="sys-ssh-command">${html(connection(d))}</code>${action('copy-command', icon('copy', 14) + '复制', 'sys-link')}<a href="/system/fail2ban">查看登录防护</a></div>
    <details class="sys-more"><summary>查看生效配置</summary>
    <dl class="sys-detail">${Object.entries(entries)
      .map(([k, label]) => `<dt>${label}</dt><dd>${html(c[k] || '—')}</dd>`)
      .join('')}</dl>
    ${note('全局配置来自 sshd -T。Match 规则可能单独影响特定用户。连接示例使用当前域名，反向代理或隧道用户请替换为服务器地址。')}</details>`,
  )
  const managed = d.managed && d.active && !d.error
  const access = card(
    head('lock-keyhole', '登录方式'),
    !managed
      ? note(!d.active ? '启动 SSH 后即可修改登录方式。' : '请检查 SSH 配置和面板配置文件是否冲突。')
      : `<form class="sys-form" data-cmd="configure">
      <div class="sys-pair">
        ${field('所有账户', choices('mode', modes, modeOf(c)))}
        ${field('root 账户', choices('rootLogin', roots, Object.hasOwn(roots, c.permitrootlogin) ? c.permitrootlogin : ''))}
      </div>
      <div role="status" id="sys-auth-hint"></div>
      ${field('SSH 端口', `<input type="number" name="port" min="1" max="65535" value="${html(/^\d+$/.test(c.port) ? c.port : '')}" placeholder="${html(c.port)}" ${d.socket ? 'disabled' : ''}>`)}
      ${d.socket ? note('端口由 systemd 的 SSH 套接字管理。') : ''}
      <details class="sys-more"><summary>连接保活</summary>
        <div class="sys-pair">
        ${field('探测间隔（秒）', `<input type="number" name="interval" min="0" value="${html(c.clientaliveinterval)}">`)}
        ${field('未响应次数', `<input type="number" name="count" min="0" value="${html(c.clientalivecountmax)}">`)}
        </div>${note('间隔填 0 可关闭保活。未响应次数填 0 可避免断开连接。')}
      </details>
      <div>${submit('校验并应用', true)}</div>
    </form>`,
  )
  return `${info}<div class="sys-grid">${access}${keyPanel(d)}</div><dialog class="sys-dialog sys-small"></dialog>`
}

function accessWarning(d, mode, root) {
  if (mode === 'password' && root === 'prohibit-password')
    return '这组设置将导致 root 无法通过密码或密钥登录。'
  if (mode === 'key' && !d.keys?.length)
    return `尚未确认 ${d.user || '当前账户'} 有可用的公钥，切换后密码将失效。`
  if (root === 'no') return 'root 无法通过 SSH 登录。'
  if (mode === 'both' && root === 'prohibit-password') return '普通账户可使用密码或密钥，root 只能使用密钥。'
  if (!mode) return '当前使用自定义认证规则。更改登录方式将替换这些规则。'
  return '修改全局方式会影响所有 SSH 账户。'
}
export function bindSSH(page, d) {
  const account = page.querySelector('#ssh-user')
  if (account)
    account.onchange = () => location.assign('/system/ssh?user=' + encodeURIComponent(account.value))
  const form = page.querySelector('[data-cmd=configure]')
  if (form) {
    const update = () => {
      const { mode, rootLogin } = form.elements
      page.querySelector('#sys-auth-hint').textContent = accessWarning(d, mode.value, rootLogin.value)
    }
    form.onchange = update
    update()
  }
}

export function sshOperation(d, cmd, f, el) {
  const name = d.user
  const result = (title, detail, fields) => ({
    title,
    detail,
    body: { action: cmd, confirm: true, name, version: d.keysVersion, ...fields },
  })
  if (cmd === 'key-add') {
    if (/-----BEGIN .*PRIVATE KEY-----/.test(f.value)) throw Error('请粘贴公钥，私钥应留在自己的电脑上。')
    return result('导入公钥', `为 ${name} 授权此公钥。`, { value: f.value.trim() })
  }
  if (cmd === 'key-generate') {
    if (f.repeat !== f.passphrase) throw Error('两次输入的私钥口令不同')
    return result('生成并授权', '', { value: f.value.trim(), passphrase: f.passphrase })
  }
  if (cmd === 'key-remove') {
    const key = d.keys[el.dataset.i]
    return result(
      '移除公钥',
      `从 ${name} 移除 ${key.comment || key.type}（${key.fingerprint}）。${d.keys.length === 1 ? '这是此文件中最后一把公钥，请确认有其他登录方式。' : ''}`,
      { value: key.id },
    )
  }
  const c = d.config
  const changes = {}
  const messages = []
  if (f.mode && f.mode !== modeOf(c)) {
    changes.mode = f.mode
    messages.push(`全局登录方式改为「${modes[f.mode]}」，自定义多因素认证及交互式认证将被替换。`)
  }
  if (f.rootLogin && f.rootLogin !== c.permitrootlogin) {
    changes.rootLogin = f.rootLogin
    messages.push('root 登录改为「' + roots[f.rootLogin] + '」。')
  }
  if (changes.mode || changes.rootLogin) messages.push(accessWarning(d, f.mode, f.rootLogin))
  if (f.port && f.port !== c.port) {
    changes.port = Number(f.port)
    messages.push(`SSH 端口改为 ${f.port}，请先放行此端口并同步调整防火墙。`)
  }
  if (f.interval !== c.clientaliveinterval || f.count !== c.clientalivecountmax) {
    if (!f.interval || !f.count) throw Error('请填写连接保活间隔和次数')
    changes.interval = Number(f.interval)
    changes.count = Number(f.count)
    messages.push(`保活间隔 ${f.interval} 秒，未响应次数 ${f.count}。`)
  }
  if (!messages.length) throw Error('设置未变化')
  messages.push('请保留当前 SSH 会话，应用后另开新窗口验证登录。')
  return {
    title: '应用 SSH 设置',
    detail: messages.join('\n'),
    body: { action: cmd, confirm: true, version: d.version, ...changes },
  }
}

export function keyDialog(dialog, d, generate) {
  const input = generate
    ? `${field('备注（选填）', '<input name="value" placeholder="例如 个人笔记本" autofocus autocomplete="off">')}
    ${field('私钥口令（选填）', '<input name="passphrase" type="password" autocomplete="new-password">')}
    ${field('确认口令', '<input name="repeat" type="password" autocomplete="new-password">')}
    ${note('将使用 Ed25519 生成密钥并添加公钥。请在下一步下载私钥，面板不会保存它。')}`
    : `${field('从本机选择 .pub 文件', '<input type="file" accept=".pub,text/plain">')}
       ${field('或粘贴一行公钥', '<textarea name="value" rows="4" required spellcheck="false" placeholder="ssh-ed25519 AAAA…"></textarea>')}
       ${note('只导入公钥。私钥请保留在自己电脑上。')}`
  dialog.innerHTML = `<form class="sys-form" data-cmd="${generate ? 'key-generate' : 'key-add'}" method="post">
    ${head('key-round', html(d.user) + (generate ? ' · 生成密钥' : ' · 导入公钥'))}
    ${input}<div class="sys-error" role="alert" hidden></div>
    <div class="sys-tools">${action('cancel', '取消')}${submit(generate ? '生成并授权' : '导入并授权', true)}</div>
  </form>`
  const picker = dialog.querySelector('input[type=file]')
  if (picker)
    picker.onchange = async () => {
      const file = picker.files[0]
      if (!file) return
      const error = dialog.querySelector('.sys-error')
      const area = dialog.querySelector('textarea')
      area.value = ''
      try {
        if (file.size > 131072) throw Error('请检查是否选择了公钥文件')
        const text = (await file.text()).trim()
        if (/-----BEGIN .*PRIVATE KEY-----/.test(text)) throw Error('这是私钥文件。请改选对应的 .pub 文件。')
        area.value = text
        error.hidden = true
      } catch (e) {
        error.textContent = e.message
        error.hidden = false
      }
    }
  dialog.showModal()
}

export function keyDownload(dialog, d, key, refresh) {
  if (!key.privateKey) throw Error('未收到私钥。请刷新密钥列表检查授权结果。')
  const filename = `id_ed25519_${d.user}`
  const url = URL.createObjectURL(new Blob([key.privateKey], { type: 'application/octet-stream' }))
  dialog.innerHTML = `<div class="sys-form">
    ${head('key-round', '公钥已添加，现在下载私钥')}
    <div class="sys-mono">${html(key.fingerprint)}</div>
    <a class="btn primary" download="${html(filename)}" href="${url}">${icon('download', 16)} 下载私钥</a>
    ${note('关闭窗口后无法再次获取这份私钥。可在下载目录中打开终端，测试以下命令。')}
    <pre>${html('chmod 600 ' + filename + '\n' + connection(d, filename))}</pre>
    ${note('Windows 用户可直接运行第二行命令。请按需替换服务器地址。')}
    <details class="sys-more"><summary>Windows 提示私钥权限过宽</summary>
      ${note('在下载目录打开 PowerShell，将这份私钥的读取权限授予当前账户，然后重试连接。')}
      <pre>${html('icacls.exe "' + filename + '" /inheritance:r /grant:r "$(whoami.exe):R"')}</pre>
    </details>
    <div class="sys-tools"><button type="button">关闭</button></div>
  </div>`
  if (!dialog.open) dialog.showModal()
  const done = dialog.querySelector('button')
  let saved = false
  dialog.oncancel = (e) => {
    if (!saved) {
      e.preventDefault()
      done.click()
    }
  }
  dialog.querySelector('a').onclick = () => {
    saved = true
    done.textContent = '完成'
  }
  done.onclick = async () => {
    if (
      saved ||
      (await confirmAction('尚未下载私钥', '关闭后无法再次获取此私钥。已添加的公钥仍会保留。', '放弃下载'))
    )
      dialog.close()
  }
  dialog.addEventListener(
    'close',
    () => {
      dialog.oncancel = null
      URL.revokeObjectURL(url)
      dialog.replaceChildren()
      refresh().catch((e) => toast(e.message, 'error'))
    },
    { once: true },
  )
}
