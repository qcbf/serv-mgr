import { $, $$, esc, icon, toast, confirmAction } from './ui.js'

function account(user) {
  return `<form class="card stack pad" data-webdav-user="${user.id}">
    <div class="between"><h3>${icon('user-round', 16)}${esc(user.username || '新增账户')}</h3>
      ${user.id ? `<button type="button" class="danger" data-delete>${icon('trash-2', 15)}删除</button>` : '<button type="button" data-cancel>取消</button>'}</div>
    <div class="formgrid">
      <label>账号<input name="username" value="${esc(user.username)}" required maxlength="128" autocomplete="off"></label>
      <label>密码<input name="password" type="password" autocomplete="new-password" ${user.passwordSet ? 'placeholder="留空沿用当前密码"' : 'required'}></label>
      <label class="full">共享目录<input name="path" value="${esc(user.path)}" required></label>
    </div>
    <div class="row actions">
      <label class="check"><input type="checkbox" name="httpDownload" ${user.httpDownload ? 'checked' : ''}>HTTP 下载</label>
      <label class="check"><input type="checkbox" name="httpPreview" ${user.httpPreview ? 'checked' : ''}>HTTP 目录预览</label>
      <button class="primary" data-save>${icon('save', 16)}保存账户</button>
    </div>
    <p class="muted">公开地址 <code>${esc(user.publicURL || '保存后生成')}</code></p>
  </form>`
}

const endpoint = '/api/webdav/users'
async function remove(api, user) {
  const { id, username } = user
  if (!(await confirmAction('删除 WebDAV 账户', `账户 ${username} 将无法继续挂载，是否删除？`, '确认删除')))
    return
  const data = { action: 'delete', id }
  try {
    return await api(endpoint, data)
  } catch (err) {
    if (err.status !== 409) throw err
    const deletePath = await confirmAction(
      '删除共享目录',
      `账户 ${username} 的共享目录中还有内容，是否同时删除目录及其中的所有文件？取消会删除账户并保留目录。`,
      '删除目录',
    )
    return api(endpoint, { ...data, deletePath })
  }
}

export async function render(root, api) {
  let info = await api('/api/webdav')
  if (!info.users?.length)
    info.users = [{ id: 0, username: info.username, path: info.path, passwordSet: info.passwordSet }]
  root.innerHTML = `<div class="stack webdav-page">
      <form class="card stack settings-card" data-webdav-global>
        <div><h2>${icon('folder')}WebDAV 文件挂载</h2>
          <p>可以为不同账户设置独立密码和共享目录。WebDAV 密码与面板登录密码相互独立。</p>
        </div>
        <hr>
        <div class="webdav-global-line">
          <label class="check"><input type="checkbox" name="enabled" ${info.enabled ? 'checked' : ''}>启用 WebDAV</label>
          <label>监听地址<input name="listen" value="${esc(info.listen)}" required placeholder="127.0.0.1:19801"></label>
          <button class="primary" type="submit">${icon('save', 16)}保存设置</button>
        </div>
        <p>只填写 IP 和端口，所有账户共用路径 <code>${esc(info.url || '/webdav/')}</code>。修改监听地址后需重启 ServMgr。</p>
        <div data-password-file></div>
        <details><summary>如何挂载 WebDAV</summary><p>后端监听地址用于 Nginx 转发。请用自己的域名和 HTTPS 地址挂载，例如 <code>https://dav.example.com/webdav/</code>。Windows 在“此电脑”中选择“添加一个网络位置”，macOS 在 Finder 中选择“前往 → 连接服务器”。输入挂载地址和对应的 WebDAV 账户密码，即可管理共享文件。</p></details>
      </form>
      <div class="between"><h2>${icon('user-round')}WebDAV 账户</h2><button type="button" data-add>${icon('plus', 16)}新增账户</button></div>
      <p class="muted">勾选 HTTP 下载或目录预览后，任何拥有公开地址的人都可以免密下载文件或查看目录。请仅对可公开的账户启用。</p><div class="stack" data-webdav-users>${info.users.map(account).join('')}</div>
    </div>`

  const global = $('[data-webdav-global]', root)
  const list = $('[data-webdav-users]', root)
  const add = $('[data-add]', root)
  function sync() {
    const note = $('[data-password-file]', global)
    note.hidden = !info.passwordFile
    note.className = 'notice'
    note.textContent = info.passwordFile
      ? `首个账户的随机密码保存在 ${info.passwordFile}。建议登录后为该账户设置自己的密码。`
      : ''
    add.disabled = !!$('[data-webdav-user="0"]', list)
  }
  sync()
  add.onclick = () => {
    list.insertAdjacentHTML('beforeend', account({ id: 0 }))
    sync()
    list.lastElementChild.elements.username.focus()
  }
  // Replace only the saved account. Other forms may have unsaved changes.
  async function update(action) {
    const buttons = $$('button:enabled', root)
    buttons.forEach((b) => (b.disabled = true))
    try {
      await action()
    } catch (err) {
      toast(err.message, 'error')
    } finally {
      buttons.forEach((b) => (b.disabled = false))
      sync()
    }
  }
  global.onsubmit = (event) => {
    event.preventDefault()
    update(async () => {
      const enabled = global.elements.enabled.checked
      const listen = global.elements.listen.value.trim()
      if (
        (listen !== info.listen || enabled !== info.enabled) &&
        !(await confirmAction('更改 WebDAV 服务', '监听地址或启用状态发生变化，是否继续？', '确认保存'))
      )
        return
      info = await api('/api/webdav', { enabled, listen })
      global.elements.listen.value = info.listen
      global.elements.enabled.checked = info.enabled
      toast('WebDAV 设置已保存')
    })
  }
  list.onsubmit = (event) => {
    event.preventDefault()
    const form = event.target
    const id = Number(form.dataset.webdavUser)
    const f = form.elements
    update(async () => {
      const username = f.username.value.trim()
      info = await api(endpoint, {
        id,
        username,
        path: f.path.value.trim(),
        password: f.password.value,
        httpDownload: f.httpDownload.checked,
        httpPreview: f.httpPreview.checked,
      })
      const saved = info.users.find((user) => (id ? user.id === id : user.username === username))
      form.outerHTML = account(saved)
      toast(id ? 'WebDAV 账户已保存' : 'WebDAV 账户已新增')
    })
  }
  list.onclick = (event) => {
    const button = event.target.closest('[data-cancel],[data-delete]')
    if (!button) return
    const form = button.form
    if (button.hasAttribute('data-cancel')) {
      form.remove()
      sync()
      add.focus()
      return
    }
    const user = info.users.find((u) => u.id === Number(form.dataset.webdavUser))
    update(async () => {
      const result = await remove(api, user)
      if (!result) return
      info = result
      form.remove()
      toast(info.pathRemoved ? 'WebDAV 账户和共享目录已删除' : 'WebDAV 账户已删除，共享目录已保留')
    })
  }
}
