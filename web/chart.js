import { bytes } from './ui.js'
// Reuse the same series colors across all three time scales.
export const palette = {
  cpu: '#13775b',
  memory: '#b47525',
  load: '#7862a1',
  disk: '#98652f',
  rx: '#217e89',
  tx: '#9064a4',
  read: '#4b72a2',
  write: '#bc6046',
}
const pair = (k, label) => [k, label, palette[k]]
const cpu = pair('cpu', 'CPU'),
  memory = pair('memory', '内存')
export const charts = {
  cpu: { title: 'CPU 与内存', series: [cpu, memory], percent: true },
  load: { title: '系统负载', series: [pair('load', '1 分钟负载')] },
  memory: { title: '内存使用率', series: [memory], percent: true },
  network: { title: '网络速率', series: [pair('rx', '下行'), pair('tx', '上行')], speed: true },
  io: { title: '磁盘 I/O', series: [pair('read', '读取'), pair('write', '写入')], speed: true },
  disk: { title: '磁盘使用率', series: [pair('disk', '根分区')], percent: true },
}
export const chartValue = (opt, v) =>
  opt.speed ? bytes(v) + '/s' : Number(v.toFixed(2)) + (opt.percent ? '%' : '')
function gradient(id, color) {
  return `<linearGradient id="${id}" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${color}" stop-opacity=".18"/><stop offset="1" stop-color="${color}" stop-opacity=".008"/></linearGradient>`
}
function line(xy, id, color, end, width = 2) {
  if (xy.length === 1) return `<circle cx="${xy[0][0]}" cy="${xy[0][1]}" r="3" fill="${color}"/>`
  const d = 'M' + xy.map(([x, y]) => x.toFixed(1) + ' ' + y.toFixed(1)).join('L')
  return `<path d="${d}V${end}H${xy[0][0]}Z" fill="url(#${id})"/><path d="${d}" fill="none" stroke="${color}" stroke-width="${width}" stroke-linejoin="round" stroke-linecap="round"/>`
}
export function smallChart(data, key, color) {
  if (data.length < 2) return ''
  const floor = Math.min(...data),
    height = Math.max(1, Math.max(...data) - floor),
    id = 'spark-' + key
  return `<svg class="spark" viewBox="0 0 90 36" aria-hidden="true">${gradient(id, color)}${line(
    data.map((v, i) => [1 + (88 * i) / (data.length - 1), 30 - (26 * (v - floor)) / height]),
    id,
    color,
    36,
    1.65,
  )}</svg>`
}
export function graph(box, points, key, step, pick, pinned) {
  const opt = charts[key],
    series = opt.series
  if (!points.length) {
    box.innerHTML = '<div class="empty">此时段暂无采样数据</div>'
    box.onpointermove = box.onclick = box.onkeydown = box.onpointerleave = box.onblur = null
    return
  }
  const small = box.id !== 'graph'
  const W = box.clientWidth,
    H = box.clientHeight,
    L = opt.speed ? (small ? 62 : 70) : 39,
    R = W - 10,
    T = 8,
    B = H - (small ? 22 : 25)
  const from = points[0].ts,
    to = points.at(-1).ts,
    duration = to - from
  let max = 1
  for (const [k] of series) for (const p of points) max = Math.max(max, p[k])
  const ceil = opt.percent
    ? Math.min(100, Math.ceil(max / 20) * 20)
    : opt.speed
      ? Math.max(4, 2 ** Math.ceil(Math.log2(max)))
      : Math.ceil(max * 2) / 2
  const x = (p) => (duration ? L + ((R - L) * (p.ts - from)) / duration : R)
  const y = (v) => B - ((B - T) * v) / ceil
  const format = (v) => chartValue(opt, v)
  const stamp = (ts, full) => {
    const d = new Date(ts * 1000),
      day = String(d.getMonth() + 1).padStart(2, '0') + '/' + String(d.getDate()).padStart(2, '0')
    return full
      ? day + ' ' + d.toTimeString().slice(0, 8)
      : duration / ticks >= 86400
        ? day
        : duration >= 86400
          ? day + ' ' + d.toTimeString().slice(0, 5)
          : d.toTimeString().slice(0, duration / ticks >= 60 ? 5 : 8)
  }
  let svg = `<svg width="100%" height="100%" viewBox="0 0 ${W} ${H}" aria-hidden="true">`
  const steps = small ? 2 : 4
  for (let i = 0; i <= steps; i++) {
    const v = (ceil * i) / steps
    svg += `<path d="M${L} ${y(v)}H${R}" stroke="var(--line)" stroke-dasharray="${i ? '4 4' : 'none'}"/><text x="${L - 9}" y="${y(v) + 4}" text-anchor="end">${format(v)}</text>`
  }
  const ticks = Math.max(1, Math.min(points.length - 1, Math.floor((R - L) / (duration >= 86400 ? 102 : 77))))
  for (let i = duration ? 0 : ticks; i <= ticks; i++) {
    svg += `<text x="${L + (i * (R - L)) / ticks}" y="${H - 5}" text-anchor="${i === 0 ? 'start' : i === ticks ? 'end' : 'middle'}">${stamp(from + (duration * i) / ticks)}</text>`
  }
  for (const [k, , color] of series) {
    const id = box.id + '-' + k
    svg += gradient(id, color)
    let path = []
    points.forEach((p, i) => {
      path.push([x(p), y(p[k])])
      if (!points[i + 1] || points[i + 1].ts - p.ts > Math.max(60, step) * 1.6) {
        svg += line(path, id, color, B, small ? 1.5 : 1.8)
        path = []
      }
    })
  }
  if (pinned && pinned.ts >= from && pinned.ts <= to)
    svg += `<path d="M${x(pinned)} ${T} V${B}" stroke="var(--primary)" stroke-dasharray="3 3"/>`
  box.innerHTML = svg + '<g></g></svg><div class="readout" hidden></div>'
  const marker = box.querySelector('g'),
    tip = box.querySelector('.readout')
  let index = points.length - 1
  function show(i) {
    index = i
    const p = points[i],
      pos = x(p)
    marker.innerHTML =
      `<path d="M${pos} ${T}V${B}" stroke="var(--muted)" stroke-dasharray="3 3"/>` +
      series
        .map(
          ([k, , c]) =>
            `<circle cx="${pos}" cy="${y(p[k])}" r="4" fill="${c}" stroke="white" stroke-width="1.5"/>`,
        )
        .join('')
    tip.innerHTML =
      stamp(p.ts, true) +
      series
        .map(([k, n, c]) => `<div><i style="background:${c}"></i>${n} <b>${format(p[k])}</b></div>`)
        .join('')
    tip.hidden = false
    tip.style.left =
      Math.max(0, pos + tip.offsetWidth + 12 < W ? pos + 12 : pos - tip.offsetWidth - 12) + 'px'
  }
  function nearest(e) {
    const v = e.clientX - box.getBoundingClientRect().left
    let lo = 0,
      hi = points.length - 1
    while (lo < hi) {
      const mid = (lo + hi) >> 1
      if (v > (x(points[mid]) + x(points[mid + 1])) / 2) lo = mid + 1
      else hi = mid
    }
    return lo
  }
  box.onpointermove = (e) => {
    const next = nearest(e)
    if (tip.hidden || next !== index) show(next)
  }
  box.onpointerleave = box.onblur = () => {
    marker.innerHTML = ''
    tip.hidden = true
  }
  box.onclick = (e) => {
    const p = points[nearest(e)]
    const py = e.clientY - box.getBoundingClientRect().top
    const metric = key === 'cpu' && Math.abs(y(p.memory) - py) < Math.abs(y(p.cpu) - py) ? 'memory' : key
    pick(p, metric)
  }
  box.onkeydown = (e) => {
    if (e.key === 'Enter') pick(points[index], key)
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault()
      show(Math.max(0, Math.min(points.length - 1, index + (e.key === 'ArrowRight' ? 1 : -1))))
    }
  }
}
