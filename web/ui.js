import icons from 'app:icons'

export const esc = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  )
export const icon = (name, size = 18) =>
  `<svg aria-hidden="true" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round">${icons[name] || ''}</svg>`
export const $ = (s, el = document) => el.querySelector(s)
export const $$ = (s, el = document) => [...el.querySelectorAll(s)]
export const bytes = (v, dec = 1) => {
  if (!Number.isFinite(v)) return '—'
  const k = Math.max(0, Math.min(5, Math.floor(Math.log2(Math.max(1, v)) / 10)))
  return Number((v / 1024 ** k).toFixed(k ? dec : 0)) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'][k]
}
export function toast(msg, type) {
  const el = document.createElement('div')
  el.className = 'toast ' + (type === 'error' ? 'error' : '')
  el.innerHTML = icon(type === 'error' ? 'circle-alert' : 'circle-check') + `<span>${esc(msg)}</span>`
  $('#toasts').append(el)
  setTimeout(() => el.remove(), type === 'error' ? 6000 : 3000)
}
export function modal(title, body, action, submit, cls = 'primary') {
  const d = document.createElement('dialog')
  d.className = 'popup'
  d.innerHTML = `<form><div class="between"><h2>${esc(title)}</h2><button type="button" class="bare close" aria-label="关闭">${icon('x')}</button></div>
 <div class="popup-body">${body}</div><div class="row popup-actions"><button class="close" type="button">取消</button><button class="${cls}">${esc(action)}</button></div></form>`
  document.body.append(d)
  d.onclose = () => d.remove()
  $$('.close', d).forEach((el) => (el.onclick = () => d.close()))
  $('form', d).onsubmit = async (e) => {
    e.preventDefault()
    try {
      if ((await submit(new FormData(e.target))) !== false) d.close('ok')
    } catch (err) {
      toast(err.message, 'error')
    }
  }
  d.showModal()
  return d
}
export function confirmAction(title, text, label = '确认') {
  return new Promise((resolve) => {
    const d = modal(title, `<p class="prewrap">${esc(text)}</p>`, label, () => true, 'danger')
    d.addEventListener('close', () => resolve(d.returnValue === 'ok'))
  })
}
export function reveal(button, input) {
  button.onclick = () => {
    const hide = input.type === 'text'
    input.type = hide ? 'password' : 'text'
    button.innerHTML = icon(hide ? 'eye' : 'eye-off')
    input.focus()
  }
}
