import { esc as h } from './ui.js'

export const date = (ts) => (ts ? new Date(ts * 1000).toLocaleDateString('zh-CN') : '—')
export const button = (op, text, style = '', disabled = false) =>
  `<button type="button" data-op="${op}" class="svc-btn ${style}" ${disabled ? 'disabled' : ''}>${h(text)}</button>`
export const primary = (op, text, disabled) => button(op, text, 'svc-primary', disabled)
export const danger = (op, text = '删除') => button(op, text, 'svc-danger')
export const badge = (value, ok = true) => `<span class="svc-badge ${ok ? 'svc-on' : ''}">${h(value)}</span>`

export function table(title, headers, items, controls, cells, empty, searchable = true) {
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
    <div class="svc-ops">${searchable && items.length ? '<input type="search" aria-label="搜索当前列表" placeholder="搜索当前列表">' : ''}${controls}</div>
    </div><div class="svc-scroll"><table><thead><tr>${headers.map((t) => '<th>' + t + '</th>').join('')}</tr></thead>
    <tbody>${rows}</tbody></table></div>
    <div class="svc-none" ${items.length ? 'hidden' : ''}>${items.length ? '未找到匹配的记录' : empty}</div></div>`
}
