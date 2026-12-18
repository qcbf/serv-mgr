import { $, $$, bytes, esc, icon, modal, toast } from './ui.js'
import { uploadSystemFile } from './file-upload.js'

const filePath = (directory, name) => (directory === '/' ? '' : directory) + '/' + name
const directoryLabel = (directory) =>
  `<p class="term-transfer-path muted">当前目录 <code>${esc(directory)}</code></p>`

export function uploadFile(api, directory) {
  const dialog = modal(
    '上传文件',
    `${directoryLabel(directory)}
    <label>本地文件<input type="file" name="file" required></label>
    <p class="term-transfer-status" role="status" hidden></p>`,
    '上传',
    async (form) => {
      if (submit.disabled) return false
      const file = form.get('file')
      if (!file?.name || file.name.includes('/') || file.name === '.' || file.name === '..') return false
      const path = filePath(directory, file.name)
      for (const control of controls) control.disabled = true
      status.hidden = false
      status.classList.remove('error')
      status.textContent = `正在上传 ${file.name}（${bytes(file.size)}）…`
      try {
        if (!(await uploadSystemFile(api, path, file))) {
          status.hidden = true
          return false
        }
        toast(`已上传 ${path}`)
      } catch (err) {
        status.classList.add('error')
        status.textContent = err.message
        return false
      } finally {
        for (const control of controls) control.disabled = false
      }
    },
  )
  const submit = $('.popup-actions .primary', dialog)
  const status = $('.term-transfer-status', dialog)
  const controls = $$('input, button', dialog)
  dialog.setAttribute('aria-label', '上传文件')
  dialog.addEventListener('cancel', (event) => {
    if (submit.disabled) event.preventDefault()
  })
  return dialog
}

export function downloadFile(api, directory) {
  const dialog = modal(
    '下载文件',
    `${directoryLabel(directory)}
    <label>文件名<input type="search" name="query" autocomplete="off" placeholder="搜索当前目录"></label>
    <p class="term-transfer-status muted" role="status">正在读取文件…</p>
    <ul class="term-transfer-files" aria-label="可下载的文件" hidden></ul>
    <div class="row" data-pages hidden>
      <button type="button" data-prev>上一页</button><span class="muted" data-page></span>
      <button type="button" data-next>下一页</button>
    </div>`,
    '搜索',
    (form) => {
      load(1, form.get('query').trim())
      return false
    },
  )
  const status = $('.term-transfer-status', dialog)
  const list = $('.term-transfer-files', dialog)
  const pages = $('[data-pages]', dialog)
  const searchButton = $('.popup-actions .primary', dialog)
  const previous = $('[data-prev]', pages)
  const next = $('[data-next]', pages)
  let page = 1
  let query = ''
  let more = false
  dialog.setAttribute('aria-label', '下载文件')
  $('.popup-actions .close', dialog).textContent = '关闭'

  async function load(targetPage, search = query) {
    if (searchButton.disabled) return
    searchButton.disabled = previous.disabled = next.disabled = true
    status.hidden = false
    status.classList.remove('error')
    status.textContent = '正在读取文件…'
    try {
      const params = new URLSearchParams({ path: directory, page: targetPage, q: search })
      const result = await api('/api/system/files?' + params)
      if (!dialog.open) return
      page = result.page
      query = search
      more = result.more
      const files = result.entries.filter((entry) => entry.kind === 'file')
      list.innerHTML = files
        .map(({ name, size }) => {
          const url = '/api/system/download?path=' + encodeURIComponent(filePath(directory, name))
          return `<li><a href="${url}" download="${esc(name)}"><span>${esc(name)}</span>
            <small class="muted">${bytes(size)}</small>${icon('download', 15)}</a></li>`
        })
        .join('')
      list.scrollTop = 0
      list.hidden = !files.length
      status.hidden = !!files.length
      pages.hidden = page === 1 && !more
      status.textContent = pages.hidden ? '没有可下载的文件' : '本页没有可下载的文件'
      $('[data-page]', pages).textContent = '第 ' + page + ' 页'
    } catch (err) {
      status.classList.add('error')
      status.textContent = err.message
    } finally {
      searchButton.disabled = false
      previous.disabled = page === 1
      next.disabled = !more
    }
  }

  previous.onclick = () => load(page - 1)
  next.onclick = () => load(page + 1)
  load(1)
  return dialog
}
