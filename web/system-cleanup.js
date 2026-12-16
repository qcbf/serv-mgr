import { $, $$, icon, bytes, toast, confirmAction } from './ui.js'
import { action, card, head, html, field, note, status, submit } from './system-ui.js'

const endpoint = '/api/system/cleanup'
const running = (job) => ['scanning', 'cleaning'].includes(job.phase)
const when = (t) => new Date(t * 1000).toLocaleString('zh-CN', { hour12: false })
const count = (n) => n.toLocaleString('zh-CN')
const names = (all, ids) =>
  all
    .filter((c) => ids?.includes(c.id))
    .map((c) => c.name)
    .join('、')
const daysInput = (n) => `<input type="number" name="days" min="1" max="3650" step="1" required value="${n}">`
const periods = [[-1, '每天'], ...[1, 2, 3, 4, 5, 6, 0].map((i) => [i, '每周' + '日一二三四五六'[i]])]
const removed = (j) =>
  `已清理 ${count(j.removed)} 个文件，约 ${bytes(j.freed)}${j.skipped ? '，跳过 ' + count(j.skipped) + ' 个' : ''}`

function issues(j) {
  return (
    (j.error ? `<p class="sys-error" role="alert">${html(j.error)}</p>` : '') +
    (j.errors
      ? `<details class="sys-more clean-issues"><summary>有 ${j.errors} 处异常，查看详情</summary>
    ${(j.warnings || []).map((w) => note(html(w))).join('')}</details>`
      : '')
  )
}

function fileList(title, files) {
  if (!files?.length) return ''
  return `<div class="clean-samples"><b>${title} · 按占用从大到小显示，最多 6 项</b>
  ${files.map((f) => `<div><code>${html(f.path)}</code><span>${bytes(f.bytes)}</span></div>`).join('')}</div>`
}

function categories(d, ready) {
  const groups = d.job.groups || {}
  const list = [...d.categories]
  if (ready)
    list.sort(
      (a, b) =>
        (groups[b.id]?.bytes || 0) - (groups[a.id]?.bytes || 0) ||
        (groups[b.id]?.total || 0) - (groups[a.id]?.total || 0),
    )
  const rows = list
    .map((c) => {
      const g = groups[c.id]
      const label = `<div class="clean-label"><b>${html(c.name)}</b><span>${html(c.info)}</span></div>`
      if (!ready) return `<div class="clean-row">${label}</div>`
      const stats = `<div class="clean-sizes"><span>${bytes(g?.total || 0)}</span>
      <span>${count(g?.count || 0)}</span><b>${bytes(g?.bytes || 0)}</b></div>`
      const box = `<input type="checkbox" name="category" aria-label="${html(c.name)}" value="${html(c.id)}" ${g?.count ? 'checked' : 'disabled'}>`
      const detail = fileList('可清理', g?.samples) + fileList('保留', g?.retained)
      return `<div class="clean-row">
      ${box}${
        detail
          ? `<details><summary>${label}${stats}${icon('chevron-down', 15)}</summary>${detail}</details>`
          : `<div class="clean-empty">${label}${stats}</div>`
      }
      </div>`
    })
    .join('')
  if (!ready) return `<div class="clean-list">${rows}</div>`
  return `<div class="clean-list clean-ready">
    <div class="clean-columns"><label class="sys-checkbox"><input type="checkbox" id="clean-all" checked>全部类别</label>
      <div class="clean-sizes"><span>已占用</span><span>可清理文件</span><span>预计释放</span></div></div>
      ${rows}</div>`
}

function scanPanel(d) {
  const j = d.job,
    active = running(j),
    ready = j.phase === 'ready'
  const scan = `<form class="sys-tools" id="clean-scan"><label>保留最近 ${daysInput(j.days || 7)} 天</label>
    ${submit(icon('search', 15) + (j.phase ? '重新扫描' : '开始扫描'), !ready || !j.count)}</form>`
  const controls = active
    ? action('cancel', j.phase === 'scanning' ? '停止扫描' : '停止清理', 'danger')
    : scan
  let body = ''
  if (active) {
    body = `<div class="clean-result" role="status"><progress aria-label="任务执行中"></progress>
      <strong>${j.automatic ? '定时任务 · ' : ''}${j.phase === 'scanning' ? '正在扫描' : '正在清理'}</strong>
      <span>已检查 ${count(j.scanned)} 个文件 · ${j.phase === 'scanning' ? '找到 ' + count(j.count) + ' 个可清文件，约 ' + bytes(j.bytes) : removed(j)}</span>
      <code>${html(j.location)}</code></div>`
  } else if (ready) {
    body = `<div class="clean-result" role="status"><strong>${j.count ? '预计可释放 ' + bytes(j.bytes) : '没有符合条件的文件'}</strong>
      <span>已检查 ${count(j.scanned)} 个文件 · 保留最近 ${j.days} 天 · ${when(j.finished)}</span>
      ${j.count ? `<a class="sys-link" download href="${endpoint}?manifest=${encodeURIComponent(j.id)}">${icon('download', 14)}下载完整清单</a>` : ''}
      </div>`
  } else if (j.phase) {
    const title = {
      done: '清理完成',
      failed: '任务失败',
      expired: '扫描结果已过期，请重新扫描',
      cancelled: '任务已停止',
    }[j.phase]
    body = `<div class="clean-result" role="status"><strong>${j.automatic ? '定时任务 · ' : ''}${title}</strong>
      <span>${j.categories?.length ? removed(j) : '已检查 ' + count(j.scanned) + ' 个文件'} · ${when(j.finished)}</span></div>`
  }
  const hint = active
    ? '任务在服务器后台运行，关闭页面后仍会继续。'
    : ready
      ? '展开类别查看文件示例。保留当前日志、近期文件和检测到正在使用的文件。清单有效期为 12 小时。'
      : '递归检查常用日志、缓存和临时目录。扫描只生成清单，完成后可按类别选择清理。'
  body += issues(j) + note(hint)
  if (!active) body += categories(d, ready)
  if (ready && j.count)
    body += `<div class="sys-footer clean-selection">
    <span id="clean-total" role="status"></span>${action('clean', icon('eraser', 15) + '清理所选', 'primary')}</div>`
  return card(head('hard-drive', '深度扫描', controls), body)
}

function schedulePanel(d) {
  const s = d.schedule
  return card(
    head('calendar-days', '定时清理', status(s.enabled, '已开启', '未开启')),
    `
    <form class="sys-form" id="clean-schedule">
    <label class="sys-checkbox"><input name="enabled" type="checkbox" ${s.enabled ? 'checked' : ''}>启用定时清理</label>
    <div class="clean-fields">
    ${field('执行周期', `<select name="weekday">${periods.map(([i, n]) => `<option value="${i}" ${i === s.weekday ? 'selected' : ''}>${n}</option>`).join('')}</select>`)}
    ${field('执行时间', `<input type="time" name="time" value="${html(s.time)}" required>`)}
    ${field('保留天数', daysInput(s.days))}
    </div>
    <div><b>自动清理范围</b>
      <div class="clean-options">${d.categories
        .map(
          (c) => `<label class="sys-checkbox" title="${html(c.info)}">
      <input name="category" type="checkbox" value="${html(c.id)}" ${s.categories?.includes(c.id) ? 'checked' : ''}>${html(c.name)}</label>`,
        )
        .join('')}</div>
    </div>
    <div><p class="sys-note" id="clean-next"></p>
    ${note('由面板在后台执行。停机错过的任务会在重启后补跑一次。')}</div>
    <div>${submit('保存计划')}</div>
    </form>`,
  )
}

function historyPanel(d) {
  const rows = (d.history || [])
    .map(
      (j) => `<details class="clean-history">
    <summary><span>${when(j.finished)} · ${j.automatic ? '定时' : '手动'}</span>
    <b>${j.phase === 'failed' ? '失败' : j.phase === 'cancelled' ? '已停止' : bytes(j.freed)}${j.errors ? ' · 有异常' : ''}</b></summary>
    ${note(html(names(d.categories, j.categories)) + ' · 保留 ' + j.days + ' 天')}
    ${note(removed(j))}${issues(j)}</details>`,
    )
    .join('')
  return card(head('clock', '清理记录'), rows || note('暂无记录。这里会显示最近 10 次清理结果。'))
}

export function renderCleanup(root, initial, api) {
  root.innerHTML = `<div class="sys-page stack">
    <div class="sys-top"><h2>清理</h2>${action('refresh', icon('refresh-cw', 15) + '刷新')}</div>
    ${initial.root ? '' : '<div class="sys-warning">当前只能查看状态。扫描、清理和保存计划需要 root 权限。</div>'}
    <div id="clean-error" role="alert" class="sys-error" hidden></div>
    <div class="clean-layout"><div id="clean-manual"></div>
      <div class="stack"><div id="clean-plan"></div><div id="clean-runs"></div></div></div>
    </div>`
  let data,
    timer,
    busy = false
  const manual = $('#clean-manual', root),
    plan = $('#clean-plan', root),
    error = $('#clean-error', root)
  function selection() {
    const boxes = $$('input[name=category]:not(:disabled)', manual)
    const selected = boxes.filter((el) => el.checked).map((el) => el.value)
    const all = $('#clean-all', manual)
    if (all) {
      all.checked = !!boxes.length && selected.length === boxes.length
      all.indeterminate = !!selected.length && !all.checked
      all.disabled = !boxes.length
    }
    const total = $('#clean-total', manual)
    if (!total) return
    const sum = (key) => selected.reduce((n, id) => n + data.job.groups[id][key], 0)
    const changed = Number($('#clean-scan', manual).elements.days.value) !== data.job.days
    const label = `${count(sum('count'))} 个文件，约 ${bytes(sum('bytes'))}`
    total.textContent = changed ? '保留天数已修改，请重新扫描。' : '已选择 ' + label
    $('[data-cmd=clean]', manual).disabled = changed || !selected.length
    return { selected, label }
  }
  function draw(d, reset = false) {
    if (!data || reset || JSON.stringify(d.schedule) !== JSON.stringify(data.schedule))
      plan.innerHTML = schedulePanel(d)
    $('#clean-next', plan).textContent = '服务器时区 ' + d.zone + (d.next ? ' · 下次执行 ' + d.next : '')
    // Never reset a reviewed selection to "all" when polling the same preview.
    if (!data || running(d.job) || data.job.id !== d.job.id || data.job.phase !== d.job.phase)
      manual.innerHTML = scanPanel(d)
    if (!data || data.history?.[0]?.id !== d.history?.[0]?.id)
      $('#clean-runs', root).innerHTML = historyPanel(d)
    data = d
    if (d.root) {
      $('#clean-schedule button', plan).disabled = running(d.job)
      selection()
    } else for (const el of $$('input,select,button:not([data-cmd=refresh])', root)) el.disabled = true
  }
  function poll() {
    clearTimeout(timer)
    if (!document.hidden && (running(data.job) || data.schedule.enabled))
      timer = setTimeout(() => update(), running(data.job) ? 1400 : 30000)
  }
  async function update(payload, reset = false) {
    if (busy) return
    busy = true
    clearTimeout(timer)
    error.hidden = true
    try {
      if (payload) await api(endpoint, { ...payload, confirm: true })
      const d = await api(endpoint)
      busy = false
      draw(d, reset)
      if (payload?.action === 'schedule') toast('清理计划已保存')
    } catch (e) {
      error.hidden = false
      error.textContent = e.message
      if (payload?.action) toast(e.message, 'error')
      if (e.status === 409) {
        try {
          draw(await api(endpoint))
        } catch {}
      }
    } finally {
      busy = false
      poll()
    }
  }
  manual.oninput = (e) => {
    if (data.root && e.target.id !== 'clean-all') selection()
  }
  manual.onchange = (e) => {
    if (e.target.id === 'clean-all') {
      for (const box of $$('input[name=category]:not(:disabled)', manual)) box.checked = e.target.checked
      selection()
    }
  }
  root.onclick = async (e) => {
    const cmd = e.target.closest('button[data-cmd]')?.dataset.cmd
    if (!cmd || busy) return
    if (cmd === 'refresh') return update(undefined, true)
    const id = data.job.id
    if (cmd === 'cancel') return update({ action: 'cancel', id })
    if (cmd === 'clean') {
      const { selected, label } = selection()
      const message = `${names(data.categories, selected)}\n将永久删除 ${label}。保留最近 ${data.job.days} 天，跳过已变化的文件。此操作无法撤销。`
      if (await confirmAction('清理所选文件', message, '确认清理'))
        await update({ action: 'clean', id, categories: selected })
    }
  }
  root.onsubmit = async (e) => {
    e.preventDefault()
    if (busy) return
    const form = new FormData(e.target)
    const days = Number(form.get('days'))
    if (e.target.id === 'clean-scan') return update({ action: 'scan', days })
    const schedule = {
      enabled: form.has('enabled'),
      time: form.get('time'),
      weekday: Number(form.get('weekday')),
      days,
      categories: form.getAll('category'),
    }
    if (schedule.enabled) {
      if (!schedule.categories.length) return toast('请至少选择一个自动清理类别', 'error')
      const period = periods.find(([n]) => n === schedule.weekday)[1]
      const message = `${period} ${schedule.time} 按服务器时间执行，保留最近 ${days} 天。\n自动清理 ${names(data.categories, schedule.categories)}。文件删除后无法恢复。`
      if (!(await confirmAction('启用定时清理', message, '保存并启用'))) return
    }
    await update({ action: 'schedule', schedule }, true)
  }
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) clearTimeout(timer)
    else if (running(data.job) || data.schedule.enabled) update()
  })
  draw(initial)
  poll()
}
