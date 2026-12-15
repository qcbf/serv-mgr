import { icon, esc, toast } from './ui.js'
export const html = (s) => esc(String(s ?? ''))
export const action = (k, label, cls = '', extra = '') =>
  `<button type="button" data-cmd="${k}" class="${cls}" ${extra}>${label}</button>`
export const status = (yes, on = '运行中', off = '未启动') =>
  `<span class="sys-state ${yes ? 'sys-ok' : ''}">${yes ? on : off}</span>`
export const head = (ico, text, tools = '') =>
  `<header class="sys-header"><h3>${icon(ico, 18)}${text}</h3>${tools}</header>`
export const card = (heading, body) => `<section class="card pad">${heading}${body}</section>`
export const field = (title, control) => `<label class="sys-field"><span>${title}</span>${control}</label>`
export const submit = (label, primary = false) =>
  `<button type="submit" ${primary ? 'class="primary"' : ''}>${label}</button>`
export const note = (s) => `<p class="sys-note">${s}</p>`
export const selectOptions = (items, selected) =>
  items
    .map((v) => `<option value="${html(v)}" ${v === selected ? 'selected' : ''}>${html(v)}</option>`)
    .join('')

export async function copyText(text) {
  if (!text) throw Error('没有可复制的内容')
  if (navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text)
      toast('已复制')
      return
    } catch {}
  }
  const input = document.createElement('textarea')
  input.value = text
  document.body.append(input)
  input.select()
  try {
    if (!document.execCommand('copy')) throw Error('请手动选择并复制')
    toast('已复制')
  } finally {
    input.remove()
  }
}
