// Use the native textarea so selection, undo, mobile keyboards and IME stay intact.
export function editorTools(form, text, offset = 1) {
  const bar = document.createElement('div')
  bar.className = 'text-tools'
  bar.innerHTML = `<input type="search" aria-label="查找正文" placeholder="查找 · Ctrl + F">
    <button type="button" data-prev>上一处</button><button type="button" data-next>下一处</button>
    <input type="text" inputmode="numeric" aria-label="跳转行号" placeholder="行号">
    <button type="button" data-go>跳转</button><small role="status"></small>`
  const code = text.closest('.site-code') || text
  code.before(bar)
  const [find, line] = bar.querySelectorAll('input')
  const status = bar.querySelector('small')
  function update() {
    const count = text.value.split('\n').length + offset - 1
    line.max = count
    status.textContent = '共 ' + count + ' 行'
  }
  function show(start, end) {
    const row = text.value.slice(0, start).split('\n').length - 1
    text.focus({ preventScroll: true })
    text.setSelectionRange(start, end)
    text.scrollTop = row * parseFloat(getComputedStyle(text).lineHeight) - text.clientHeight / 2
    status.textContent = '第 ' + (row + offset) + ' 行'
  }
  function search(back) {
    const key = find.value
    if (!key) return find.focus()
    const v = text.value
    let pos = back
      ? text.selectionStart
        ? v.lastIndexOf(key, text.selectionStart - 1)
        : -1
      : v.indexOf(key, text.selectionEnd)
    if (pos < 0) pos = back ? v.lastIndexOf(key) : v.indexOf(key)
    if (pos < 0) status.textContent = '未找到'
    else show(pos, pos + key.length)
  }
  bar.querySelector('[data-prev]').onclick = () => search(true)
  bar.querySelector('[data-next]').onclick = () => search(false)
  function jump() {
    const row = Number(line.value)
    if (!Number.isInteger(row) || row < offset || row > Number(line.max)) {
      status.textContent = '行号超出范围'
      line.value = ''
      return
    }
    const rows = text.value.split('\n')
    const pos = rows.slice(0, row - offset).reduce((n, s) => n + s.length + 1, 0)
    show(pos, pos + rows[row - offset].length)
  }
  bar.querySelector('[data-go]').onclick = jump
  bar.onkeydown = (e) => {
    if (e.key !== 'Enter' || e.isComposing || e.keyCode === 229 || e.target.tagName !== 'INPUT') return
    e.preventDefault()
    if (e.target === find) search(e.shiftKey)
    else jump()
  }
  text.addEventListener('input', update)
  form.addEventListener('keydown', (e) => {
    if (e.isComposing || e.keyCode === 229 || !(e.ctrlKey || e.metaKey)) return
    const key = e.key.toLowerCase()
    if (key === 'f') {
      e.preventDefault()
      if (text.selectionStart !== text.selectionEnd)
        find.value = text.value.slice(text.selectionStart, text.selectionEnd)
      find.focus()
      find.select()
    }
    if (key === 's') {
      e.preventDefault()
      if (!form.querySelector('[type=submit]').disabled) form.requestSubmit()
    }
  })
  update()
  return bar
}
