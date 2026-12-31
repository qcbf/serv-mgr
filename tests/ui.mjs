// Browser integration test for a disposable local Linux instance.
import { chromium } from 'playwright-core'
import assert from 'node:assert/strict'
import { readFileSync, mkdirSync } from 'node:fs'
const baseURL = process.env.SERV_MGR_TEST_URL || 'http://127.0.0.1:19080'
assert.equal(new URL(baseURL).hostname, '127.0.0.1')
const secret = readFileSync(
  process.env.SERV_MGR_TEST_PASSWORD_FILE || '.local/linuxverify/initial-password',
  'utf8',
).trim()
const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || 'msedge', headless: true })
const errors = []
const path = '.local/screens/'
mkdirSync(path, { recursive: true })
let page
try {
  const ctx = await browser.newContext({ baseURL, viewport: { width: 1366, height: 768 }, locale: 'zh-CN' })
  page = await ctx.newPage()
  page.setDefaultTimeout(12000)
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (e) => {
    if (e.type() === 'error') errors.push(e.text().slice(0, 200))
  })
  const shot = async (name) => page.screenshot({ path: path + name + '.png', fullPage: true })
  await page.goto('/')
  await page.waitForSelector('.login')
  await shot('login')
  await page.fill('[name=password]', secret)
  const [history] = await Promise.all([
    page.waitForResponse((res) => new URL(res.url()).pathname === '/api/monitor/history'),
    page.click('button.primary'),
  ])
  assert.equal(history.status(), 200)
  assert.equal(history.headers()['content-type'], 'application/zip')
  assert.equal(new URL(history.url()).searchParams.get('format'), 'zip')
  await page.waitForSelector('#metrics .metric')
  await page.waitForSelector('#rank td')
  assert.equal(await page.locator('#metrics .metric').count(), 6)
  assert.equal(await page.inputValue('#range'), '604800')
  assert.equal(await page.locator('.plot svg').count(), 3)
  await page.locator('.expand-trend').first().click()
  assert.equal(await page.inputValue('#chart-type'), 'network')
  const metric = await page.locator('button[data-chart="cpu"]').elementHandle()
  await metric.click()
  assert(await metric.evaluate((el) => el.isConnected && el.getAttribute('aria-pressed') === 'true'))
  assert.equal(await page.inputValue('#chart-type'), 'cpu')
  const status = await (await ctx.request.get('/api/monitor/now')).json()
  assert(status.supported && status.mem.total > 0 && status.host)
  console.log(
    'Linux',
    status.os,
    status.cores,
    'CPU,',
    Math.round(status.mem.total / 1048576),
    'MiB. Top RSS:',
    status.top.memory.map((p) => [p.name, Math.round(p.rss / 1024) + ' KiB']),
  )
  await shot('overview')
  assert(
    await page.evaluate(
      () => document.querySelector('#memory').getBoundingClientRect().bottom <= innerHeight,
    ),
  )
  await page.setViewportSize({ width: 1152, height: 768 })
  assert(await page.locator('#memory').evaluate((el) => el.getBoundingClientRect().bottom <= innerHeight))
  await page.setViewportSize({ width: 1366, height: 768 })
  const stamp = await page.locator('#update').innerText()
  await page.waitForFunction((t) => document.querySelector('#update').innerText !== t, stamp, {
    timeout: 16000,
  })
  assert(await metric.evaluate((el) => el.isConnected))
  await page.selectOption('#range', 'custom')
  await page.locator('dialog .primary').click()
  await page.waitForSelector('#edit-period:visible')
  await page.click('#edit-period')
  await page.keyboard.press('Escape')
  await page.selectOption('#range', '3600')
  await page.waitForSelector('#graph svg')
  await page.locator('#graph').click()
  await page.waitForSelector('#pin:visible')
  await page.click('#pin')
  await page.click('button[data-key="memory"]')
  await page.click('button[data-chart="network"]')
  assert.equal(await page.inputValue('#chart-type'), 'network')
  await page.setViewportSize({ width: 390, height: 844 })
  await shot('mobile')
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await page.setViewportSize({ width: 1366, height: 800 })
  const [other] = await Promise.all([
    ctx.waitForEvent('page'),
    page.locator('nav a[href="/terminal/shell"]').click({ button: 'middle' }),
  ])
  const frames = [],
    sent = []
  other.on('pageerror', (e) => errors.push(e.message))
  other.on('websocket', (ws) => {
    ws.on('framereceived', (e) => frames.push(e.payload.toString()))
    ws.on('framesent', (e) => {
      if (Buffer.isBuffer(e.payload)) sent.push(e.payload)
    })
  })
  other.setDefaultTimeout(15000)
  await other.waitForSelector('#term-state.connected')
  assert.equal(await other.locator('.term-tools a[href="/terminal/settings"]').count(), 1)
  await other.locator('.xterm-helper-textarea').focus()
  await other.keyboard.type("printf 'PTY_%s\\n' OK")
  await other.keyboard.press('Enter')
  await assertEventually(() => frames.join('').includes('PTY_OK'))
  await checkShiftEnter(other, sent)
  await checkIME(other, sent, frames)
  await checkTerminalClipboard(other, sent, frames)
  await checkTerminalFiles(other)
  await other.click('#term-search')
  await other.locator('.term-find input').fill('PTY_OK')
  await other.click('#term-next')
  await other
    .locator('.term-find small')
    .filter({ hasText: /\d+ \/ \d+/ })
    .waitFor()
  await other.click('#term-dismiss')
  await other.click('#term-add')
  await other.waitForSelector('#term-state.connected')
  assert.equal(await other.locator('.term-label').count(), 2)
  await other.screenshot({ path: path + 'terminal.png', fullPage: true })
  await checkTmux(other)
  await other.setViewportSize({ width: 375, height: 812 })
  assert(await other.locator('.term-tools').evaluate((el) => el.clientHeight <= 36))
  await other.click('#term-draft')
  assert(await other.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await other.screenshot({ path: path + 'terminal-mobile.png' })
  await other.close()
  console.log('PTY input/output, multiple shells, and browser middle-click passed')
  for (const key of [
    'overview/traffic',
    'overview/pressure',
    'system/host',
    'system/files',
    'system/network',
    'system/ssh',
    'system/fail2ban',
    'system/swap',
    'system/cleanup',
    'docker/containers',
    'docker/images',
    'docker/networks',
    'docker/volumes',
    'sites/list',
    'sites/logs',
    'sites/certificates',
    'terminal/settings',
    'settings/general',
    'settings/webdav',
    'settings/daemon',
    'settings/monitor',
    'settings/security',
    'settings/update',
  ]) {
    await page.goto('/' + key)
    await page.waitForSelector('main:not(:has(.loader)):not(:empty)')
    if (key === 'settings/daemon') await page.waitForSelector('.daemon-facts')
    if (key.startsWith('docker') || key.startsWith('sites')) {
      await page.waitForSelector('.svc-card')
      assert.equal(await page.locator('.svc-error[role=alert]').count(), 0, key)
    }
    const content = await page.locator('main').innerText()
    assert(content.length > 5, key)
    if (key.startsWith('docker')) assert.match(content, /Docker/)
    if (key.startsWith('sites')) assert.match(content, key === 'sites/certificates' ? /证书/ : /Nginx|日志/)
    if (key === 'terminal/settings') {
      assert.equal(await page.locator('nav a[href="/terminal/settings"]').count(), 1)
      assert.equal(await page.locator('nav a[href="/terminal/preferences"]').count(), 0)
      assert.equal(await page.locator('[name=terminalLimit]').getAttribute('max'), null)
      assert.equal(await page.locator('[name=idleMinutes]').getAttribute('max'), null)
      assert.equal(await page.inputValue('[name=theme]'), 'paper')
      await page.selectOption('[name=theme]', 'light')
      await page.fill('[name=font]', '18')
      await page.click('main button.primary')
      await page.waitForSelector('main [role=status]:has-text("已保存")')
      await page.reload()
      await page.waitForSelector('.terminal-preview')
      assert.equal(await page.inputValue('[name=font]'), '18')
      assert.equal(await page.inputValue('[name=theme]'), 'light')
      await page.selectOption('[name=theme]', 'night')
      await shot('terminal-settings')
      await page.setViewportSize({ width: 375, height: 812 })
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      await page.setViewportSize({ width: 1366, height: 800 })
      for (const alias of ['/settings/terminal', '/terminal/preferences']) {
        await page.goto(alias)
        assert.equal(new URL(page.url()).pathname, '/terminal/settings')
      }
    }
    if (key === 'settings/webdav') {
      const username = page.locator('[data-webdav-user] [name=username]').first()
      await username.fill('draft')
      await page.click('[data-add]')
      await page.setViewportSize({ width: 360, height: 800 })
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      await page.click('[data-cancel]')
      assert.equal(await username.inputValue(), 'draft')
      assert(await page.isEnabled('[data-add]'))
      await page.setViewportSize({ width: 1366, height: 800 })
    }
    if (key === 'settings/daemon') {
      assert.match(await page.locator('.daemon-page').innerText(), /serv-mgr\.service/)
      const status = await (await ctx.request.get('/api/daemon')).json()
      if (!status.available || status.issue)
        assert.equal(await page.locator('.daemon-actions button').count(), 0)
    }
    if (key === 'settings/update') {
      const info = await (await ctx.request.get('/api/update')).json()
      assert(info.supported && info.version && info.platform.startsWith('linux/'))
      assert.equal(await page.innerText('#current-version'), info.version)
      const submit = page.locator('main button.primary')
      assert(await submit.isDisabled())
      await page.setInputFiles('#update-file', {
        name: 'empty.zip',
        mimeType: 'application/zip',
        buffer: Buffer.alloc(0),
      })
      assert(await submit.isDisabled())
      await page.setInputFiles('#update-file', {
        name: 'test.zip',
        mimeType: 'application/zip',
        buffer: Buffer.from('test'),
      })
      const endpoint = '**/api/update?confirm=1'
      await page.route(endpoint, (route) => route.fulfill({ json: { restarting: false } }))
      try {
        const [upload] = await Promise.all([
          page.waitForRequest((r) => r.method() === 'POST' && new URL(r.url()).pathname === '/api/update'),
          submit.click(),
        ])
        assert.equal(upload.postData(), 'test')
        await page.getByRole('status').filter({ hasText: '未收到重启确认' }).waitFor()
        assert.equal(await page.locator('dialog[open]').count(), 0)
        assert(await submit.isEnabled())
      } finally {
        await page.unroute(endpoint)
      }
      await page.setViewportSize({ width: 375, height: 812 })
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      await page.setViewportSize({ width: 1366, height: 800 })
    }
    if (key === 'settings/general') {
      assert.equal(await page.locator('[name=home] option[value="/system/cleanup"]').count(), 1)
      assert.equal(await page.locator('[name=home] option[value="/settings/update"]').count(), 1)
      assert.equal(await page.locator('a[href="/settings/https"]').count(), 0)
      assert.equal(await page.locator('a[href="/settings/terminal"]').count(), 0)
      for (const name of ['hours', 'sessionLimit', 'loginAttempts']) {
        const input = page.locator('input[name=' + name + ']')
        assert.equal(await input.getAttribute('max'), null)
        assert.equal(await input.getAttribute('min'), '0')
      }
      for (const name of ['loginWindowMinutes', 'loginBanMinutes'])
        assert.equal(await page.getAttribute('[name=' + name + ']', 'min'), '1')
      await page.locator('[data-client]').filter({ hasText: '当前来源' }).waitFor()
      await shot('settings-general')
      await page.selectOption('#bind-mode', '127.0.0.1')
      await shot('settings-loopback')
      assert.equal(await page.inputValue('input[name=bind]'), '127.0.0.1')
      assert.match(await page.innerText('#bind-hint'), /Nginx/)
      await page.selectOption('#bind-mode', '0.0.0.0')
      assert.equal(await page.inputValue('input[name=bind]'), '0.0.0.0')
      assert(await page.locator('#bind-hint').isHidden())
    }
    if (key === 'settings/monitor') {
      await page.click('main button.primary')
      await page.waitForSelector('main [role=status]:has-text("已保存")')
    }
    if (key === 'system/cleanup') {
      await page.locator('#clean-schedule').waitFor()
      assert.match(content, /定时清理/)
      assert.match(content, /软件包缓存/)
      await checkCleanup(page)
    }
    if (key === 'system/files') {
      await page.click('[data-cmd=create-text]')
      const edit = page.locator('.sys-dialog textarea')
      await edit.fill('one\n你好\nthree')
      await edit.press('Control+f')
      await page.fill('[aria-label=查找正文]', '你好')
      await page.press('[aria-label=查找正文]', 'Enter')
      assert.equal(await edit.evaluate((el) => el.value.slice(el.selectionStart, el.selectionEnd)), '你好')
      await page.fill('[aria-label=跳转行号]', '3')
      await page.click('[data-go]')
      assert.equal(await edit.evaluate((el) => el.value.slice(el.selectionStart, el.selectionEnd)), 'three')
      await page.keyboard.press('Escape')
      await page.click('dialog.popup .close')
      assert.equal(await edit.inputValue(), 'one\n你好\nthree')
      await page.click('[data-cmd=cancel]')
      await page.click('dialog.popup .danger')
      await edit.waitFor({ state: 'hidden' })
    }
    if (['settings/monitor', 'system/files', 'docker/containers', 'system/host'].includes(key))
      await shot(key.replace('/', '-'))
  }
  await checkSiteEditor(page)
  await checkLogs(page)
  await page.click('#logout')
  await page.click('dialog .danger')
  await page.waitForSelector('.login')
  assert.equal((await ctx.request.get('/api/monitor/now')).status(), 401)
  assert.equal((await ctx.request.get('/api/update')).status(), 401)
  assert.deepEqual(errors, [])
  console.log(
    'Dashboard, range selection, process snapshot, service detection, system, settings and logout passed',
  )
} catch (e) {
  if (page) {
    console.log('View:', page.url(), (await page.locator('body').innerText()).slice(0, 400), errors)
    await page.screenshot({ path: path + 'error.png' })
  }
  throw e
} finally {
  await browser.close()
}
async function assertEventually(fn) {
  for (let i = 0; i < 100; i++) {
    if (fn()) return
    await new Promise((r) => setTimeout(r, 80))
  }
  throw Error('expected PTY response')
}

async function checkTerminalFiles(page) {
  const directory = '/tmp/serv-mgr transfer-' + Date.now().toString(36)
  const filename = '状态 & 数据.bin'
  const payload = Buffer.from([0, 13, 10, 255, 42])
  const replacement = Buffer.from([255, 42, 0])
  const downloadURL = '/api/system/download?' + new URLSearchParams({ path: directory + '/' + filename })
  const shell = page.locator('.term-node:not([hidden])')
  const dialog = page.locator('dialog[open]')
  const overwrite = dialog.filter({
    has: page.getByRole('heading', { name: '覆盖同名文件', exact: true }),
  })
  async function command(value, marker) {
    await shell.locator('.xterm-helper-textarea').focus()
    await page.keyboard.type(value)
    await page.keyboard.press('Enter')
    await shell.locator('.xterm-rows').getByText(marker, { exact: true }).waitFor()
  }
  async function fromMenu(name) {
    await shell.locator('.xterm-screen').click({ button: 'right', position: { x: 40, y: 40 } })
    await page.getByRole('menuitem', { name, exact: true }).click()
  }
  async function selectFile(buffer) {
    await dialog.getByText(directory, { exact: true }).waitFor()
    await dialog
      .locator('input[type=file]')
      .setInputFiles({ name: filename, mimeType: 'application/octet-stream', buffer })
    await dialog.getByRole('button', { name: '上传', exact: true }).click()
  }
  await command(
    `mkdir -p '${directory}/nested' && cd '${directory}' && ln -s missing shortcut && printf 'FILES_%s\\n' READY`,
    'FILES_READY',
  )
  await command(`sh -c 'cd /; printf "AGENT_%s\\n" READY; sleep 60'`, 'AGENT_READY')
  await page.click('#term-upload')
  await selectFile(payload)
  await dialog.waitFor({ state: 'hidden' })
  await fromMenu('上传文件')
  await selectFile(replacement)
  await overwrite.getByRole('button', { name: '取消', exact: true }).click()
  await overwrite.waitFor({ state: 'hidden' })
  assert.deepEqual(await (await page.request.get(downloadURL)).body(), payload)
  await dialog.getByRole('button', { name: '上传', exact: true }).click()
  await overwrite.getByRole('button', { name: '确认覆盖', exact: true }).click()
  await overwrite.waitFor({ state: 'hidden' })
  await dialog.waitFor({ state: 'hidden' })
  await fromMenu('下载文件')
  await dialog.getByText(directory, { exact: true }).waitFor()
  const file = dialog.getByRole('link', { name: filename })
  await file.waitFor()
  assert.equal(await dialog.getByRole('link').count(), 1)
  const [download] = await Promise.all([page.waitForEvent('download'), file.click()])
  assert.equal(download.suggestedFilename(), filename)
  assert.deepEqual(readFileSync(await download.path()), replacement)
  await page.keyboard.press('Escape')
  await page.click('#term-download')
  await dialog.getByText(directory, { exact: true }).waitFor()
  await dialog.getByRole('searchbox').fill('不存在的文件')
  await dialog.getByRole('button', { name: '搜索', exact: true }).click()
  await dialog.getByText('没有可下载的文件', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await shell.locator('.xterm-helper-textarea').focus()
  await page.keyboard.press('Control+c')

  const manager = await page.context().newPage()
  try {
    await manager.goto('/system/files?' + new URLSearchParams({ path: directory, mode: '644' }))
    await manager
      .locator('#sys-upload')
      .setInputFiles({ name: filename, mimeType: 'application/octet-stream', buffer: payload })
    await manager.getByRole('button', { name: '上传文件', exact: true }).click()
    const confirm = manager.getByRole('button', { name: '确认覆盖', exact: true })
    await confirm.waitFor()
    assert.deepEqual(await (await manager.request.get(downloadURL)).body(), replacement)
    const [upload] = await Promise.all([
      manager.waitForResponse(
        (res) => new URL(res.url()).pathname === '/api/system/upload' && res.request().method() === 'POST',
      ),
      confirm.click(),
    ])
    assert.equal(upload.status(), 200)
    assert.deepEqual(await (await manager.request.get(downloadURL)).body(), payload)
  } finally {
    await manager.close()
  }
  console.log('Terminal and file manager confirmed or canceled same-name uploads')
}

async function checkTmux(page) {
  const endpoint = '/api/terminal/tmux'
  const manager = page.locator('#term-tmux-manager')
  const quick = page.locator('.tmux-quick')
  const op = (name, region = manager) => region.locator(`button[data-tmux-op="${name}"]`)
  const dialog = page.locator('dialog[open]')
  const submit = () => dialog.locator('.popup-actions button').last().click()
  const { installed } = await (await page.request.get(endpoint)).json()
  await page.click('#term-tmux')
  if (!installed) {
    await manager.getByText('主机尚未安装 tmux。').waitFor()
    await op('close').click()
    return
  }
  const name = 'ui-' + Date.now().toString(36)
  await op('new-session').click()
  await dialog.locator('[name=name]').fill(name)
  await submit()
  await dialog.waitFor({ state: 'hidden' })
  await quick.waitFor()
  assert.match(await page.locator('.term-label.chosen').innerText(), new RegExp(name))
  await op('new-window', quick).click()
  await dialog.locator('[name=name]').fill('构建日志')
  await submit()
  await dialog.waitFor({ state: 'hidden' })
  await quick.getByRole('button', { name: /构建日志/ }).waitFor()
  await op('split-h', quick).click()
  const panes = manager.locator('.tmux-pane-map button')
  await panes.nth(1).waitFor()
  await op('zoom-pane').click()
  await manager.getByRole('button', { name: '恢复大小' }).waitFor()
  assert.equal(await panes.count(), 1)
  await op('zoom-pane').click()
  await panes.nth(1).waitFor()
  const shell = page.locator('.term-node:not([hidden])')
  await shell.locator('.xterm-helper-textarea').focus()
  await page.keyboard.type("cd /tmp && printf 'TMUX_%s\\n' KEPT")
  await page.keyboard.press('Enter')
  await shell.getByText(/TMUX_KEPT/).waitFor()
  await page.click('#term-download')
  await dialog.getByText('/tmp', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await op('detach').click()
  await quick.waitFor({ state: 'hidden' })
  const session = op('browse-session').filter({ hasText: name })
  await session.getByText('已分离').waitFor()
  await op('attach').click()
  await quick.waitFor()
  await op('capture-pane').click()
  assert.match(await dialog.locator('textarea').inputValue(), /TMUX_KEPT/)
  await page.keyboard.press('Escape')
  await op('kill-session').click()
  await submit()
  await session.waitFor({ state: 'detached' })
  await page.locator('#term-reconnect').waitFor()
  await op('close').click()
  await page.locator('.term-label.chosen button[aria-label="关闭此终端"]').click()
  await page.waitForSelector('#term-state.connected')
  console.log('tmux window and pane controls, detach, and session recovery passed')
}

function terminalKeys(sent, start) {
  // A prompt's cursor position report can arrive between any two keystrokes.
  return Buffer.concat(sent.slice(start))
    .toString()
    .replace(/\x1b\[\d+;\d+R/g, '')
}

async function checkShiftEnter(page, sent) {
  const rows = page.locator('.xterm-rows')
  // Request the same mode as Pi and inspect what the raw PTY receives.
  await page.keyboard.type(
    String.raw`saved=$(stty -g); stty raw -echo; printf '\033[>4;2m\r\nKEYS_%s\r\n' READY; ` +
      String.raw`dd bs=1 count=11 2>/dev/null | od -An -tx1; stty "$saved"; printf '\033[>4m\rKEYS_%s\n' DONE`,
  )
  await page.keyboard.press('Enter')
  await rows.getByText('KEYS_READY', { exact: true }).waitFor()
  const start = sent.length
  const shiftedEnter = '\x1b[27;2;13~'
  await page.keyboard.press('Shift+Enter')
  await assertEventually(() => terminalKeys(sent, start))
  assert.equal(terminalKeys(sent, start), shiftedEnter)

  await page.keyboard.press('Enter')
  await rows.getByText('KEYS_DONE', { exact: true }).waitFor()
  assert.match(await rows.innerText(), /1b 5b 32 37 3b 32 3b 31 33 7e 0d/)
  assert.equal(terminalKeys(sent, start), shiftedEnter + '\r')

  const reset = sent.length
  await page.keyboard.press('Shift+Enter')
  await assertEventually(() => terminalKeys(sent, reset))
  assert.equal(terminalKeys(sent, reset), '\r')
}

async function preedit(cdp, text) {
  await cdp.send('Input.imeSetComposition', {
    text,
    selectionStart: text.length,
    selectionEnd: text.length,
  })
}

async function checkIME(page, sent, frames) {
  const cdp = await page.context().newCDPSession(page)
  const start = sent.length
  await page.keyboard.type("printf 'MIX_%s\\n' '")
  // Real Chromium preedit/replacement, followed by IME direct input and a
  // cancelled preedit. Check wire bytes as well as the resulting PTY output.
  const compose = async (text, result) => {
    await preedit(cdp, text)
    if (result) await cdp.send('Input.insertText', { text: result })
    else await preedit(cdp, '')
  }
  await compose('abc', 'abc')
  await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Process', windowsVirtualKeyCode: 229 })
  await cdp.send('Input.insertText', { text: 'e' })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Process', windowsVirtualKeyCode: 229 })
  await compose('zhongwen', '中文')
  await compose('cancel', '')
  await compose('nihao', '你好')
  await page.keyboard.type("'")
  await page.keyboard.press('Enter')
  await assertEventually(() => terminalKeys(sent, start).endsWith('\r'))
  assert.equal(terminalKeys(sent, start), "printf 'MIX_%s\\n' 'abce中文你好'\r")
  await assertEventually(() => frames.join('').includes('MIX_abce中文你好'))
  await page.click('#term-draft')
  await page.fill('.term-draft input', 'echo 插入')
  await page.click('.term-draft .primary')
  await assertEventually(() => Buffer.concat(sent).toString().includes('echo 插入'))
  assert(!Buffer.concat(sent).toString().endsWith('\r'))
  await page.keyboard.press('Control+c')
  await cdp.detach()
}

async function checkTerminalClipboard(page, sent, frames) {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  const screen = page.locator('.xterm-screen')
  const menu = page.getByRole('menu', { name: '终端操作' })
  const copy = menu.getByRole('menuitem', { name: '复制' })
  const text = 'Pi 自动复制\n第二行'
  const encoded = Buffer.from(text).toString('base64')
  const pasted = '\x1b[200~CLIP_PASTE\r第二行\x1b[201~'
  const expected = pasted + pasted + '中文x' + pasted + '\x03'
  // Match Pi's mouse mode and OSC 52. Read bracketed pastes in raw mode
  // so the shell cannot interpret the escapes, newlines or Ctrl+C.
  await page.keyboard.type(
    String.raw`saved=$(stty -g); stty raw -echo; printf '\033[?1002h\033[?1006h\r\nCLIP_%s\r\n' DRAG; ` +
      String.raw`while IFS= read -r -n 1 key; do [ "$key" = m ] && break; done; ` +
      String.raw`printf '\033[?2004h\033]52;c;%s\007' '${encoded}'; ` +
      String.raw`dd bs=1 count=${Buffer.byteLength(expected)} 2>/dev/null | od -An -v -tx1 | tr -d ' \n'; ` +
      String.raw`stty "$saved"; printf '\033[?2004l\033[?1002l\033[?1006l\r\nCLIP_%s\n' READY`,
  )
  await page.keyboard.press('Enter')
  const marker = page.locator('.xterm-rows').getByText('CLIP_DRAG', { exact: true })
  await marker.waitFor()
  const { x, y, height } = await marker.boundingBox()
  await page.mouse.move(x + 3, y + height / 2)
  await page.mouse.down()
  await page.mouse.move(x + 70, y + height / 2, { steps: 4 })
  await page.mouse.up()
  await page.waitForFunction(async (expected) => (await navigator.clipboard.readText()) === expected, text)

  const beforeMenu = sent.length
  await screen.click({ button: 'right' })
  await copy.waitFor()
  assert(await copy.isEnabled())
  assert.doesNotMatch(Buffer.concat(sent.slice(beforeMenu)).toString(), /\x1b\[<(2|34);/)
  await page.evaluate(() => navigator.clipboard.writeText('temporary value'))
  await copy.click()
  await page.waitForFunction(async (expected) => (await navigator.clipboard.readText()) === expected, text)

  const cdp = await page.context().newCDPSession(page)
  const input = page.locator('.xterm-helper-textarea')
  const start = sent.length
  const keys = () => terminalKeys(sent, start)
  await page.evaluate(() => navigator.clipboard.writeText('CLIP_PASTE\n第二行'))
  await screen.click({ button: 'right' })
  await menu.getByRole('menuitem', { name: '粘贴' }).click()
  await assertEventually(() => keys().includes(pasted))

  // Keep focus throughout. A blur clears xterm's textarea and masks a native paste
  // left in the IME buffer, which can suppress Chromium's next compositionend.
  await page.keyboard.press('Control+Shift+v')
  assert.equal(await input.inputValue(), '')
  await preedit(cdp, 'zhongwen')
  assert.equal(await input.inputValue(), 'zhongwen')
  await cdp.send('Input.insertText', { text: '中文' })
  await page.keyboard.type('x')

  // A paste may itself interrupt an unfinished composition.
  await preedit(cdp, 'cancel')
  await page.keyboard.press('Control+Shift+v')
  assert.equal(await page.locator('.term-composition').textContent(), '')
  await page.keyboard.press('Control+c')
  await assertEventually(() => keys().endsWith('\x03'))
  assert.equal(keys(), expected)
  await cdp.detach()
  await assertEventually(() => frames.join('').includes('\nCLIP_READY'))
  assert(frames.join('').includes(Buffer.from(expected).toString('hex')))

  await page.keyboard.press('Shift+F10')
  await menu.getByRole('menuitem', { name: '全选' }).click()
  await page.keyboard.press('Control+Shift+c')
  await page.waitForFunction(async () => (await navigator.clipboard.readText()).includes('CLIP_READY'))
  console.log('OSC 52, context menu, bracketed paste, Chinese IME after paste and Ctrl+C passed')
}

// The disposable UI instance need not run Nginx. Exercise the real dialogs
// and inspect their requests without writing any host configuration.
async function checkSiteEditor(page) {
  const domain = 'demo.test'
  const generated = 'server {\n    listen 80;\n    server_name demo.test;\n}\n'
  let content = generated,
    https = false,
    deleting = false,
    deleted = false,
    sent
  const sites = '**/api/sites/**'
  await page.route(sites, async (route) => {
    const req = route.request()
    const section = new URL(req.url()).pathname.split('/').pop()
    if (section === 'list')
      return route.fulfill({
        json: {
          status: { installed: true, running: true },
          items: deleted
            ? []
            : [
                {
                  domain,
                  kind: 'proxy',
                  target: 'http://localhost:8080',
                  revision: 'v1',
                  custom: content !== generated,
                  deleting,
                  https,
                  expires: https ? 2000000000 : undefined,
                },
              ],
        },
      })
    if (section === 'config')
      return route.fulfill({ json: { content, generated, revision: 'v1', path: 'demo.test.conf' } })
    if (section === 'global')
      return route.fulfill({
        json: { content: 'http { gzip off; }\n', revision: 'g1', path: '/etc/nginx/nginx.conf' },
      })
    if (section === 'certificate-action') {
      sent = req.postDataJSON()
      https = true
      return route.fulfill({ json: { ok: true } })
    }
    if (section === 'action') {
      sent = req.postDataJSON()
      if (sent.op === 'test-upstream')
        return route.fulfill({ json: { ok: true, reachable: true, status: 200 } })
      if (sent.op === 'preview-global')
        return route.fulfill({
          json: { fields: { gzip: 'off' }, content: sent.directives ? 'http { gzip on; }\n' : sent.content },
        })
      if (sent.op === 'preview') return route.fulfill({ json: { content: generated } })
      if (sent.op === 'save-config') content = sent.content
      if (sent.op === 'delete' && sent.purge) {
        deleted = true
        return route.fulfill({ json: { ok: true, warnings: ['共享证书已保留。'] } })
      }
      return route.fulfill({ json: { ok: true } })
    }
    await route.abort()
  })
  try {
    await page.goto('/sites/list')
    await page.getByRole('button', { name: '启用 HTTPS' }).click()
    await page
      .getByRole('status')
      .filter({ hasText: `已启用 ${domain} 的 HTTPS` })
      .waitFor()
    assert.deepEqual(sent, { op: 'auto-bind', domain })
    assert.equal(new URL(page.url()).pathname, '/sites/list')
    assert.equal(await page.locator('dialog[open]').count(), 0)
    await page.locator('[data-label="访问协议"]').getByText('HTTPS', { exact: true }).waitFor()
    assert.equal(
      await page.locator('main').getByRole('link', { name: '证书', exact: true }).getAttribute('href'),
      `/sites/certificates?domain=${domain}`,
    )
    await page.click('[data-op=edit]')
    assert.equal(await page.inputValue('[name=path]'), '/')
    await page.fill('[name=path]', '/api')
    await page.click('.site-options summary')
    await page.fill('[name=keepalive]', '0')
    await page.check('[name=ipv6]')
    await page.selectOption('[name=compression]', 'off')
    await page.check('[name=stripPrefix]')
    assert.match(await page.innerText('[data-example]'), /\/api\/users → http:\/\/localhost:8080\/users/)
    await page.click('[data-add]')
    const row = page.locator('.site-route').last()
    await row.locator('[name=path]').fill('/assets/')
    await row.locator('[name=upstream]').fill('9100/public')
    assert.match(await row.innerText(), /\/assets\/users → http:\/\/127.0.0.1:9100\/public\/users/)
    await row.getByRole('button', { name: '测试连接' }).click()
    await row.getByRole('status').filter({ hasText: '连接成功' }).waitFor()
    assert.equal(sent.op, 'test-upstream')
    assert.equal(sent.path, '/assets/')
    assert.equal(sent.target, 'http://127.0.0.1:9100/public')
    await page.getByRole('button', { name: '预览配置' }).click()
    await page.locator('.svc-log').waitFor()
    assert.equal(sent.op, 'preview')
    assert.equal(sent.revision, 'v1')
    assert(sent.ipv6 && sent.gzipOff && sent.keepalive === 0)
    assert.equal(sent.proxies.length, 2)
    assert(sent.proxies[0].stripPrefix && !sent.proxies[1].stripPrefix)
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: '取消' }).click()
    await page.setViewportSize({ width: 375, height: 812 })
    await page.click('[data-op=config]')
    const editor = page.locator('.site-code textarea')
    await editor.waitFor()
    assert.equal(await editor.inputValue(), generated)
    assert(await page.locator('dialog').evaluate((d) => d.scrollWidth <= d.clientWidth))
    await editor.fill(generated + '# local changes\n')
    await page.click('.svc-footer [type=submit]')
    await page.getByText('自定义', { exact: true }).waitFor()
    assert.equal(sent.op, 'save-config')
    assert.equal(sent.revision, 'v1')
    assert.match(sent.content, /local changes/)
    await page.click('[data-op=edit]')
    await page.locator('.site-fields .notice').waitFor()
    await page.keyboard.press('Escape')
    await page.click('[data-op=config]')
    await page.click('[data-restore]')
    assert.equal(await editor.inputValue(), generated)
    await page.click('.svc-footer [type=submit]')
    await page.locator('[data-op=edit]').waitFor()
    await page.click('[data-op=global]')
    await page.click('[data-common]')
    await page.selectOption('select[name=gzip]', 'on')
    await page.locator('dialog').last().locator('button[type=submit]').click()
    await page.locator('[name=gzip]').waitFor({ state: 'detached' })
    assert.match(await editor.inputValue(), /gzip on/)
    await editor.press('Control+s')
    await editor.waitFor({ state: 'detached' })
    assert.equal(sent.op, 'save-global')
    assert.equal(sent.revision, 'g1')

    const purge = page.getByRole('checkbox', { name: '同时清理网站数据' })
    const confirm = page.getByRole('button', { name: '确认删除' })
    const dialog = page.getByRole('dialog', { name: '删除网站 · ' + domain })
    await page.click('[data-op=delete]')
    assert(await purge.isChecked())
    await purge.uncheck()
    await confirm.click()
    await dialog.waitFor({ state: 'detached' })
    assert.deepEqual(sent, { op: 'delete', domain, revision: 'v1', purge: false })

    deleting = true
    await page.getByRole('button', { name: '刷新', exact: true }).click()
    await page.getByRole('button', { name: '重试删除', exact: true }).click()
    assert(await purge.isChecked())
    await confirm.click()
    await page.getByRole('status').filter({ hasText: '共享证书已保留' }).waitFor()
    assert.deepEqual(sent, { op: 'delete', domain, revision: 'v1', purge: true })
  } finally {
    await page.unroute(sites)
    await page.setViewportSize({ width: 1366, height: 800 })
  }
}

// Never submit a real deletion or enable a timer on the test host.
async function checkCleanup(page) {
  const endpoint = '**/api/system/cleanup'
  const state = await (await page.request.get('/api/system/cleanup')).json()
  state.root = true
  state.schedule.enabled = false
  state.schedule.categories = ['system']
  state.job = {}
  let sent
  await page.route(endpoint, async (route) => {
    if (route.request().method() === 'POST') {
      sent = route.request().postDataJSON()
      if (sent.action === 'scan')
        state.job = {
          id: 'preview',
          phase: 'ready',
          days: sent.days,
          scanned: 45,
          count: 2,
          bytes: 3072,
          finished: 1800000000,
          groups: {
            system: { count: 1, total: 8192, bytes: 1024 },
            web: {
              count: 1,
              total: 2048,
              bytes: 2048,
              samples: [{ path: '/var/log/nginx/access.log.1', bytes: 2048 }],
            },
          },
        }
      if (sent.action === 'schedule') state.schedule = sent.schedule
      if (sent.action === 'clean')
        state.job = { ...state.job, phase: 'done', categories: sent.categories, removed: 1, freed: 2048 }
      return route.fulfill({ json: { ok: true } })
    }
    return route.fulfill({ json: state })
  })
  try {
    await page.reload()
    await page.fill('#clean-scan [name=days]', '14')
    await page.click('#clean-scan button')
    await page.locator('#clean-total').waitFor()
    assert.equal(sent.days, 14)
    await page.uncheck('#clean-all')
    assert(await page.isDisabled('[data-cmd=clean]'))
    await page.check('#clean-manual [value=web]')
    await page.click('.clean-row details summary')
    await page.getByText('/var/log/nginx/access.log.1').waitFor()
    await page.setViewportSize({ width: 375, height: 812 })
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    await page.click('[data-cmd=clean]')
    await page.click('dialog .popup-actions .close')
    assert.equal(sent.action, 'scan')
    await page.click('[data-cmd=clean]')
    await page.click('dialog .danger')
    await page.getByText('清理完成').waitFor()
    assert.deepEqual(sent, { action: 'clean', id: 'preview', categories: ['web'], confirm: true })
    await page.check('#clean-schedule [name=enabled]')
    await page.selectOption('#clean-schedule [name=weekday]', '2')
    await page.fill('#clean-schedule [name=time]', '03:15')
    await page.click('#clean-schedule button')
    await page.click('dialog .danger')
    await page.locator('#clean-plan .sys-ok').waitFor()
    assert.equal(sent.schedule.weekday, 2)
    assert.equal(sent.schedule.time, '03:15')
    assert.deepEqual(sent.schedule.categories, ['system'])
  } finally {
    await page.unroute(endpoint)
    await page.setViewportSize({ width: 1366, height: 800 })
  }
}

async function checkLogs(page) {
  const pattern = '**/api/docker/**'
  await page.route(pattern, (route) => {
    const url = new URL(route.request().url())
    const items = url.pathname.endsWith('/logs')
      ? 'hello\n' + url.searchParams.get('stream') + ' ' + url.searchParams.get('tail')
      : [{ Id: '123456789abc', State: 'running', Image: 'example', Names: ['/web'] }]
    return route.fulfill({ json: { items, status: { running: true, installed: true } } })
  })
  try {
    await page.goto('/docker/containers')
    await page.click('[data-op=logs]')
    await page.selectOption('[name=tail]', '500')
    await page.selectOption('[name=stream]', 'stderr')
    await page.locator('.svc-log').filter({ hasText: 'stderr 500' }).waitFor()
    await page.fill('[data-filter]', 'STDERR')
    assert.equal(await page.innerText('.svc-log'), 'stderr 500')
    const download = page.waitForEvent('download')
    await page.click('[data-export]')
    assert.equal(readFileSync(await (await download).path(), 'utf8'), 'stderr 500')
    await page.keyboard.press('Escape')
  } finally {
    await page.unroute(pattern)
  }
}
