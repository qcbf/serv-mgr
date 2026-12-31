import { icon, esc, $, $$, bytes, options, toast, modal } from './ui.js'
import { graph, charts, smallChart, palette, chartValue } from './chart.js'
import { unzipSync } from 'fflate'

async function readHistory(res) {
  const files = unzipSync(new Uint8Array(await res.arrayBuffer()), {
    filter: ({ name, originalSize }) => name === 'history.json' && originalSize <= 1024 * 1024,
  })
  return JSON.parse(new TextDecoder().decode(files['history.json']))
}

const fmt = (n, d = 1) => (Number.isFinite(n) ? n.toFixed(d) : '—')
const date = (t) => new Date(t * 1000)
const pad = (n) => String(n).padStart(2, '0')
const day = (t) => pad(date(t).getMonth() + 1) + '/' + pad(date(t).getDate())
const time = (t) => date(t).toTimeString().slice(0, 8)
const long = (t) => day(t) + ' ' + time(t)
const uptime = (s) =>
  [
    s >= 86400 ? Math.floor(s / 86400) + ' 天' : '',
    s >= 3600 ? (Math.floor(s / 3600) % 24) + ' 小时' : '',
    (Math.floor(s / 60) % 60) + ' 分钟',
  ]
    .filter(Boolean)
    .join(' ')
const total = (t) => t.rx + t.tx
const detail = (url, label) => `<a href="${url}" class="detail">${label} ${icon('chevron-right', 14)}</a>`
const indicator = (name, color) => `<span class="ind"><i style="background:${color}"></i>${name}</span>`
const segmented = (id, options, key) =>
  `<div class="segment" id="${id}">${Object.entries(options)
    .map(([v, label]) => `<button data-key="${v}" aria-pressed="${v === key}">${label}</button>`)
    .join('')}</div>`
function toggle(selector, property, key) {
  for (const b of $$(selector)) b.setAttribute('aria-pressed', b.dataset[property] === key)
}
const rankings = { cpu: 'CPU', memory: '内存', io: 'I/O' }
const ranges = {
  3600: '近 1 小时',
  21600: '近 6 小时',
  86400: '近 24 小时',
  604800: '近 7 天',
  2592000: '近 30 天',
  custom: '自定义',
}
const kpis = [
  ['load', '系统负载', 'gauge', palette.load],
  ['cpu', 'CPU 使用率', 'cpu', palette.cpu],
  ['memory', '内存使用率', 'memory-stick', palette.memory],
  ['network', '网络速率', 'arrow-up-down', palette.rx],
  ['io', '磁盘 I/O', 'activity', palette.read],
  ['disk', '磁盘使用率', 'hard-drive', palette.disk],
]
function tiles() {
  return kpis
    .map(
      ([
        key,
        label,
        i,
        color,
      ]) => `<button class="metric" style="--accent:${color}" data-chart="${key}" title="查看${label}趋势">
  <span class="row"><span class="badge-icon">${icon(i, 14)}</span>${label}</span>
  <span class="metric-value"></span><span class="metric-note"></span><span class="metric-spark"></span></button>`,
    )
    .join('')
}
function updateTiles(s, points) {
  const { current: c, mem: m, storage: d } = s
  const speed = (value) => (bytes(value) + '/s').split(' ')
  const vals = {
    load: [fmt(c.load, 2), '', '5m ' + fmt(c.load5 || 0, 2) + '　15m ' + fmt(c.load15 || 0, 2)],
    cpu: [fmt(c.cpu), '%', s.cores + ' 核心 · ' + s.processes + ' 进程'],
    memory: [fmt(c.memory), '%', bytes(m.total - m.available) + ' / ' + bytes(m.total)],
    network: [...speed(c.rx), icon('arrow-up', 12) + ' ' + bytes(c.tx) + '/s 上行'],
    io: [...speed(c.read), '写入 ' + bytes(c.write) + '/s'],
    disk: [fmt(c.disk), '%', bytes(d.used) + ' / ' + bytes(d.total)],
  }
  for (const [key, , , color] of kpis) {
    const tile = $('#metrics [data-chart="' + key + '"]')
    const [num, unit, hint] = vals[key]
    const prefix = key === 'network' ? icon('arrow-down', 15) : key === 'io' ? '<small>读</small>' : ''
    $('.metric-value', tile).innerHTML = s.supported ? `${prefix}${num}<small>${unit}</small>` : '—'
    $('.metric-note', tile).innerHTML = s.supported ? hint : '未采集'
    const series = points.map((p) => (key === 'io' ? p.read + p.write : p[key === 'network' ? 'rx' : key]))
    $('.metric-spark', tile).innerHTML = smallChart(series, key, color)
  }
}

function trafficView(t, more) {
  const used = total(t.month)
  const amount = t.quota ? Math.min(100, (100 * used) / t.quota) : 0
  return `<div class="between"><h2>流量统计</h2>${more ? detail('/settings/monitor', '统计设置') : detail('/overview/traffic', '查看详情')}</div>
 <div class="meter-head between"><span class="muted">本月已用</span><span><b>${bytes(used, 2)}</b> ${t.quota ? ' / ' + bytes(t.quota) : ' / 不限额'}</span></div>
 <div class="meter"><i style="width:${t.quota ? amount : used ? (100 * t.month.rx) / used : 0}%;background:${t.alert ? 'var(--red)' : palette.rx}"></i><i style="width:${!t.quota && used ? (100 * t.month.tx) / used : 0}%;background:${palette.tx}"></i></div>
 <div class="flow-table"><table><thead><tr><th>时段</th><th>${indicator('下行', palette.rx)}</th><th>${indicator('上行', palette.tx)}</th><th>合计</th></tr></thead>
 <tbody>${[
   ['今日', t.today],
   ['昨日', t.yesterday],
   ['本月', t.month],
 ]
   .map(
     ([title, val]) =>
       `<tr><td>${title}</td><td>${bytes(val.rx, 2)}</td><td>${bytes(val.tx, 2)}</td><td>${bytes(total(val), 2)}</td></tr>`,
   )
   .join('')}</tbody></table></div>
 <div class="between muted footnote"><span>${t.firstDay} 至 ${t.lastDay}</span><span>预计　<b>${bytes(t.forecast, 2)}</b></span></div>`
}
function memoryView(s, more) {
  const m = s.mem
  const row = (label, v, all, color) =>
    `<div class="memrow"><span>${label}</span><div class="meter"><i style="width:${all ? Math.min((v / all) * 100, 100) : 0}%;background:${color}"></i></div><b>${bytes(v, 2)}</b></div>`
  return `<div class="between"><h2>内存与压力</h2>${more ? detail('/system/swap', '管理 Swap') : detail('/overview/pressure', '查看详情')}</div>
 <div class="memrows">
 ${row('可用内存', m.available, m.total, palette.cpu)}
 ${row('缓存占用', m.cached, m.total, palette.read)}
 ${row('Swap 已用', m.swapUsed, m.swapTotal, palette.memory)}
 </div>
 <div class="between psi-head"><span>PSI <span class="muted">· 10 秒</span></span><span class="muted">OOM 事件　<b>${s.oom?.reduce((n, x) => n + x.count, 0) || 0}</b></span></div>
 <div class="psi">${Object.entries(rankings)
   .map(([k, v]) => `<div>${v} <b>${s.psi[k] == null ? '—' : fmt(s.psi[k], 2) + '%'}</b></div>`)
   .join('')}</div>`
}
function extra(s, tab, cfg) {
  if (tab === 'status') return
  if (tab === 'traffic') {
    $('#more').innerHTML = `<h2>统计规则</h2><dl>${[
      ['统计网卡', esc(cfg.interface || '自动排除常见虚拟网卡')],
      ['流量重置日', '每月 ' + cfg.resetDay + ' 日'],
      ['本月额度', cfg.quotaGiB ? cfg.quotaGiB + ' GiB' : '不限额'],
      ['预计本月使用', bytes(s.traffic.forecast, 2)],
    ]
      .map(([l, v]) => `<div class="between"><dt>${l}</dt><dd>${v}</dd></div>`)
      .join(
        '',
      )}</dl><p class="muted">按服务器本地日期结算。每月不足重置日期时取最后一天。预测值按账期内已记录的上下行总量推算，首个账期可能不完整。</p>`
  } else {
    $('#more').innerHTML =
      `<h2>OOM 事件记录</h2><p class="muted">根据内核 oom_kill 计数器变动记录，最多展示最近 20 条。</p>
  ${s.oom?.length ? `<table><thead><tr><th>采集时间</th><th>次数</th></tr></thead><tbody>${s.oom.map((e) => `<tr><td>${long(e.ts)}</td><td>${e.count}</td></tr>`).join('')}</tbody></table>` : '<div class="empty">暂未记录到 OOM 事件</div>'}`
    $('#memory').insertAdjacentHTML(
      'beforeend',
      `<p class="muted footnote">物理内存 ${bytes(s.mem.total)}　Swap 总量 ${bytes(s.mem.swapTotal)}。PSI 表示最近 10 秒内至少有一个任务等待资源的时间占比。内核未提供该指标时显示为 —。</p>`,
    )
  }
}

function topView(s, key, pin) {
  const snap = pin ? pin.snap : s.top,
    rows = snap?.[key] || []
  const source = snap?.reason
    ?.split(',')
    .map(
      (k) =>
        ({ periodic: '定时快照', live: '实时采样', cpu: 'CPU 峰值', memory: '内存峰值', io: 'I/O 峰值' })[k],
    )
    .join(' · ')
  $('#pin').hidden = !pin
  $('#when').innerHTML = pin
    ? !snap
      ? '所选时间附近暂无进程快照'
      : `${long(snap.ts)} · ${source}${snap.ts !== pin.at ? '（最近记录）' : ''}`
    : `<span class="live-dot"></span>实时采样　${s.current.ts ? time(s.current.ts) : '—'}`
  $('#rank').innerHTML = rows.length
    ? `<table><thead><tr><th>进程名</th><th>PID</th><th class="${key === 'cpu' ? 'selected' : ''}">CPU</th><th class="${key === 'memory' ? 'selected' : ''}">内存</th><th class="splitio ${key === 'io' ? 'selected' : ''}">读/s</th><th class="splitio ${key === 'io' ? 'selected' : ''}">写/s</th><th class="combined ${key === 'io' ? 'selected' : ''}">I/O /s</th></tr></thead>
 <tbody>${rows.map((p, i) => `<tr><td title="${esc(p.name)}"><em>${i + 1}</em>${esc(p.name)}</td><td>${p.pid}</td><td>${fmt(p.cpu)}%</td><td>${bytes(p.rss)}</td><td class="splitio">${bytes(p.read)}</td><td class="splitio">${bytes(p.write)}</td><td class="combined">${bytes(p.read + p.write)}</td></tr>`).join('')}</tbody></table>`
    : `<div class="empty">${pin ? '快照中无活跃进程' : key === 'io' ? '当前没有磁盘读写活动' : key === 'cpu' ? '当前未采集到活跃的 CPU 进程' : '等待进程采样'}</div>`
}
export async function render(root, tab, api) {
  const status = tab === 'status'
  const [first, cfg] = await Promise.all([api('/api/monitor/now'), api('/api/monitor/settings')])
  let s = first,
    key = tab === 'traffic' ? 'network' : tab === 'pressure' ? 'memory' : 'cpu'
  let rank = key === 'memory' ? 'memory' : 'cpu',
    pin = null,
    pickID = 0,
    historyID = 0
  let span = 604800,
    custom = null,
    h = { step: 60, points: [] },
    live = [],
    lastSync = 0
  root.innerHTML = `<div class="stack dash">
 <div class="between hostline"><div class="host"></div><div class="row controls">
 <span id="update" class="muted"></span><button id="refresh" title="立即刷新" aria-label="立即刷新">${icon('refresh-cw', 15)}</button>
 <a href="/terminal/shell" target="_blank" class="btn primary" rel="noopener" aria-label="打开终端">${icon('terminal', 16)} <span>打开终端</span></a>
 </div></div>
 <div id="warnings" class="notice" hidden></div>
 ${status ? `<div id="metrics" class="card">${tiles()}</div>` : ''}
 <div class="dash-main">
 <section class="card pad chart-card">
 <div class="between chart-heading"><div class="row"><h2>资源趋势</h2><span class="tip muted">${icon('mouse-pointer-click', 14)} 点击曲线回溯进程</span></div><div class="row"><select id="chart-type" aria-label="指标">${options(
   Object.entries(charts).map(([k, v]) => [k, v.title]),
   key,
 )}</select>
 <label class="period">${icon('calendar-days', 15)}<select id="range" aria-label="统计时间范围">${options(Object.entries(ranges), String(span))}</select></label></div></div>
 <div class="between legends"><div id="legend" class="row"></div><div class="row"><span id="resolution"></span><button id="edit-period" hidden class="bare" title="修改统计时间" aria-label="修改统计时间">${icon('pencil', 14)}</button></div></div>
 <div id="graph" class="plot" tabindex="0" role="group" aria-label="历史曲线，方向键选择时间，回车查看进程"></div>
 
 </section>
 <section class="card pad top-card">
 <div class="between rank-head"><h2>进程排行 <small>TOP 5</small></h2>
 <div class="row snapshot"><span id="when"></span><button id="pin" class="bare" hidden>返回实时</button></div>${segmented('ranking', rankings, rank)}</div>
 <div id="rank"></div></section></div>
 <div class="dash-aux${status ? ' summary' : ''}">
 ${
   status
     ? ['a', 'b']
         .map(
           (id) => `<section class="card pad trend-mini">
  <div class="between"><h2></h2><button type="button" class="bare expand-trend">切换到主图 ${icon('expand', 13)}</button></div>
  <div class="legends"></div><div id="plot-${id}" role="group" tabindex="0" class="plot"></div>
 </section>`,
         )
         .join('')
     : ''
 }
 ${tab !== 'pressure' ? '<section id="traffic" class="card pad"></section>' : ''}
 ${tab !== 'traffic' ? '<section id="memory" class="card pad"></section>' : ''}
 ${!status ? '<section id="more" class="card pad"></section>' : ''}</div></div>`
  const chart = $('#graph')
  function display() {
    $('.host').innerHTML =
      `<div class="row"><h1>${esc(s.host || '服务器状态')}</h1><span class="state"><span class="live-dot"></span>已连接</span></div>
  <div class="muted">${esc(s.os)} <span class="kernel">· ${esc(s.kernel)}</span> · 已运行 ${uptime(s.uptime)}</div>`
    $('#update').textContent = (s.current.ts ? time(s.current.ts) + ' 更新　' : '') + '5 秒刷新'
    const warn = !s.supported
      ? '当前系统未提供 Linux 监控数据。'
      : s.traffic.alert
        ? '本月流量已达到设置的额度，请检查流量统计。'
        : ''
    $('#warnings').textContent = warn
    $('#warnings').hidden = !warn
    if (status) updateTiles(s, live)
    if (!pin) topView(s, rank, null)
    if ($('#traffic')) $('#traffic').innerHTML = trafficView(s.traffic, !status)
    if ($('#memory')) $('#memory').innerHTML = memoryView(s, !status)
    extra(s, tab, cfg)
  }
  const mini = $$('.trend-mini', root)
  for (const tile of mini)
    $('.expand-trend', tile).onclick = () => {
      choose(tile.dataset.type)
      if (innerWidth < 981) chart.scrollIntoView({ block: 'center' })
    }
  function legend(pts, type) {
    return charts[type].series
      .map(([k, name, color]) => {
        if (!pts.length) return indicator(name, color)
        const peak = pts.reduce((max, p) => Math.max(max, p[k]), 0)
        const value = chartValue(charts[type], peak)
        return `<span>${indicator(name, color)} <b>${value}</b></span>`
      })
      .join('')
  }
  function draw() {
    const pts = h.points
    const res = h.step < 60 ? h.step + ' 秒' : h.step % 3600 ? h.step / 60 + ' 分钟' : h.step / 3600 + ' 小时'
    $('#chart-type').value = key
    $('#legend').innerHTML = '<span>峰值</span>' + legend(pts, key)
    toggle('#metrics .metric', 'chart', key)
    const others = ['network', 'io', 'cpu'].filter((k) => k !== key)
    mini.forEach((tile, i) => {
      const type = others[i]
      tile.dataset.type = type
      $('h2', tile).textContent = charts[type].title
      $('.legends', tile).innerHTML = '<span>峰值</span>' + legend(pts, type)
      const plot = $('.plot', tile)
      plot.setAttribute('aria-label', charts[type].title + '趋势，方向键选择时间，回车查看进程')
      graph(plot, pts, type, h.step, pick, pin?.point)
    })
    $('#edit-period').hidden = !custom
    $('#resolution').textContent =
      (custom ? long(custom.from) + ' – ' + long(custom.to) + ' · ' : '') + res + ' / 点'
    graph(chart, pts, key, h.step, pick, pin?.point)
  }
  async function pick(point, metric = key) {
    const nextRank = Object.hasOwn(rankings, metric) ? metric : rank
    const at =
      metric === 'load' || metric === 'network' || metric === 'disk'
        ? point.ts
        : point[nextRank + 'At'] || point.ts
    const id = ++pickID
    try {
      const snap = await api('/api/monitor/top?at=' + at)
      if (id !== pickID) return
      rank = nextRank
      pin = { snap, point, at }
      toggle('#ranking button', 'key', rank)
      topView(s, rank, pin)
      draw()
      if (innerWidth < 960) $('.top-card').scrollIntoView({ block: 'nearest', behavior: 'smooth' })
    } catch (e) {
      toast(e.message, 'error')
    }
  }
  function reset() {
    ++pickID
    pin = null
    topView(s, rank, null)
    draw()
  }
  function choose(type) {
    key = type
    if (Object.hasOwn(rankings, type)) {
      rank = type
      toggle('#ranking button', 'key', rank)
    }
    reset()
  }
  $('#chart-type').onchange = (e) => choose(e.target.value)
  if (status)
    $('#metrics').onclick = (e) => {
      const b = e.target.closest('button')
      if (b) choose(b.dataset.chart)
    }
  $('#ranking').onclick = (e) => {
    const b = e.target.closest('button')
    if (b) {
      ++pickID
      rank = b.dataset.key
      toggle('#ranking button', 'key', rank)
      topView(s, rank, pin)
    }
  }
  $('#pin').onclick = reset
  async function history() {
    const end = s.current.ts || Math.floor(Date.now() / 1000)
    const range = custom || { from: end - span, to: end }
    const id = ++historyID
    const fetchRange = (r) => {
      const query = new URLSearchParams({ ...r, limit: r.to - r.from <= 3600 ? 730 : 400, format: 'zip' })
      return api('/api/monitor/history?' + query, undefined, readHistory)
    }
    let result = await fetchRange(range)
    // A fresh server has too few full-week buckets. Keep the requested range,
    // and increase the resolution of the portion for which we have samples.
    if (id !== historyID) return
    const start = result.points[0]?.ts
    if (start && result.step > 5 && range.to - start < (range.to - range.from) / 3) {
      result = await fetchRange({ from: Math.min(start, range.to - 5), to: range.to })
    }
    if (id !== historyID) return
    h = result
    lastSync = Date.now()
    return true
  }
  async function changeRange(value, dates) {
    custom = dates || null
    if (!custom) span = Number(value)
    ++pickID
    pin = null
    topView(s, rank, null)
    try {
      if (await history()) draw()
    } catch (e) {
      toast(e.message, 'error')
    }
  }
  $('#edit-period').onclick = customPeriod
  $('#range').onchange = (event) => {
    if (event.target.value !== 'custom') return changeRange(event.target.value)
    customPeriod()
  }
  function customPeriod() {
    const local = (t) => new Date(t * 1000 - date(t).getTimezoneOffset() * 60000).toISOString().slice(0, 16)
    const end = s.current.ts || Math.floor(Date.now() / 1000)
    const box = modal(
      '选择统计时间',
      `<div class="stack"><label>开始时间<input type="datetime-local" name="from" required value="${local(custom?.from || end - span)}"></label><label>结束时间<input type="datetime-local" name="to" required value="${local(custom?.to || end)}"></label><p class="muted">按浏览器本地时间显示，${cfg.retentionDays ? '当前历史保留 ' + cfg.retentionDays + ' 天' : '历史数据一直保留'}。</p></div>`,
      '应用',
      (fields) => {
        const from = Date.parse(fields.get('from')) / 1000,
          to = Date.parse(fields.get('to')) / 1000
        if (!(to > from)) {
          $('p', box).textContent = '结束时间须晚于开始时间。'
          return false
        }
        changeRange('custom', { from, to })
      },
    )
    box.addEventListener('close', () => {
      $('#range').value = custom ? 'custom' : String(span)
    })
  }
  // Append just the latest sample. Periodically reconcile peaks with the server.
  function merge(c) {
    if (!c.ts) return
    if (live.at(-1)?.ts !== c.ts) {
      live.push(c)
      if (live.length > 48) live.shift()
    }
    if (custom) return
    const ts = Math.floor(c.ts / h.step) * h.step
    const last = h.points.at(-1)
    if (!last || last.ts < ts) h.points.push({ ...c, ts, cpuAt: c.ts, memoryAt: c.ts, ioAt: c.ts })
    else {
      if (c.cpu > last.cpu) last.cpuAt = c.ts
      if (c.memory > last.memory) last.memoryAt = c.ts
      if (c.read + c.write > last.read + last.write) last.ioAt = c.ts
      for (const k of ['load', 'cpu', 'memory', 'disk', 'rx', 'tx', 'read', 'write'])
        last[k] = Math.max(c[k], last[k])
    }
    while (h.points[0]?.ts < c.ts - span) h.points.shift()
  }
  async function refresh(force = false) {
    const btn = $('#refresh')
    if (btn.disabled) return
    btn.disabled = true
    try {
      const prev = s.current.ts
      s = await api('/api/monitor/now')
      const changed = prev !== s.current.ts
      if (changed) merge(s.current)
      display()
      const sync = force || (!custom && (s.current.ts - prev > 12 || Date.now() - lastSync > 300000))
      if (sync ? await history() : changed && !custom) draw()
    } catch (e) {
      $('#update').textContent = '刷新失败'
      $('#warnings').hidden = false
      $('#warnings').textContent = '刷新失败，当前显示上一次采样。' + e.message
    } finally {
      btn.disabled = false
    }
  }
  $('#refresh').onclick = () => refresh(true)
  await history()
  live = h.points.slice(-47)
  merge(s.current)
  display()
  // The first ResizeObserver notification also draws the initial charts.
  const observer = new ResizeObserver(draw)
  for (const plot of $$('.plot', root)) observer.observe(plot)
  document.onvisibilitychange = () => {
    if (!document.hidden) refresh()
  }
  setInterval(() => {
    if (!document.hidden) refresh()
  }, 5000)
}
