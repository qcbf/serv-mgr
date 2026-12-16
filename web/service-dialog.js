import { esc as h } from './ui.js'

export const note = (text) => `<div class="svc-muted">${h(text)}</div>`
export const options = (values, selected) =>
  values
    .map(
      ([value, label]) =>
        `<option value="${h(value)}" ${value === selected ? 'selected' : ''}>${h(label)}</option>`,
    )
    .join('')
export const field = (label, key, placeholder, value = '', attrs = 'required') =>
  `<label>${label}<input name="${key}" placeholder="${h(placeholder)}" value="${h(value)}" ${attrs}></label>`

export function modal(view, title, content, submit, save, dangerous = false) {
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
    if (form.getAttribute('aria-busy') === 'true') e.preventDefault()
  }
  form.onsubmit = async (e) => {
    e.preventDefault()
    if (!save || run.disabled) return
    const fields = Object.fromEntries(new FormData(form))
    const buttons = [...form.querySelectorAll('button:enabled')]
    form.setAttribute('aria-busy', 'true')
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
      form.removeAttribute('aria-busy')
      buttons.forEach((b) => (b.disabled = false))
      run.textContent = submit
    }
  }
  dialog.showModal()
  return form
}
