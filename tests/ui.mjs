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
  await page.click('button[data-chart="cpu"]')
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
  const stamp = await page.locator('#update').innerText()
  await page.waitForFunction((t) => document.querySelector('#update').innerText !== t, stamp, {
    timeout: 16000,
  })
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
  const frames = []
  other.on('pageerror', (e) => errors.push(e.message))
  other.on('websocket', (ws) => ws.on('framereceived', (e) => frames.push(e.payload.toString())))
  other.setDefaultTimeout(15000)
  await other.waitForSelector('#term-state.connected')
  assert.equal(await other.locator('.term-tools a[href="/terminal/settings"]').count(), 1)
  await other.locator('.xterm-helper-textarea').focus()
  await other.keyboard.type("printf 'PTY_%s\\n' OK")
  await other.keyboard.press('Enter')
  await assertEventually(() => frames.join('').includes('PTY_OK'))
  await other.click('#term-search')
  await other.locator('.term-find input').fill('PTY_OK')
  await other.click('#term-next')
  await other.click('#term-dismiss')
  await other.click('#term-add')
  await other.waitForSelector('#term-state.connected')
  assert.equal(await other.locator('.term-label').count(), 2)
  await other.screenshot({ path: path + 'terminal.png', fullPage: true })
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
    'docker/containers',
    'docker/images',
    'sites/list',
    'sites/certificates',
    'terminal/settings',
    'settings/general',
    'settings/daemon',
    'settings/monitor',
    'settings/security',
  ]) {
    await page.goto('/' + key)
    await page.waitForSelector('main:not(:has(.loader)):not(:empty)')
    const content = await page.locator('main').innerText()
    assert(content.length > 5, key)
    if (key.startsWith('docker') || key.startsWith('sites')) assert.match(content, /安装/)
    if (key === 'terminal/settings') {
      assert.equal(await page.locator('nav a[href="/terminal/settings"]').count(), 1)
      assert.equal(await page.locator('nav a[href="/terminal/preferences"]').count(), 0)
      assert.equal(await page.locator('[name=terminalLimit]').getAttribute('max'), null)
      assert.equal(await page.locator('[name=idleMinutes]').getAttribute('max'), null)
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
    if (key === 'settings/daemon') {
      await page.waitForSelector('.daemon-facts')
      assert.match(await page.locator('.daemon-page').innerText(), /serv-mgr\.service/)
      const status = await (await ctx.request.get('/api/daemon')).json()
      if (!status.available || status.issue)
        assert.equal(await page.locator('.daemon-actions button').count(), 0)
    }
    if (key === 'settings/general') {
      assert.equal(await page.locator('a[href="/settings/https"]').count(), 0)
      assert.equal(await page.locator('a[href="/settings/terminal"]').count(), 0)
      for (const name of ['hours', 'sessionLimit', 'loginAttempts']) {
        const input = page.locator('input[name=' + name + ']')
        assert.equal(await input.getAttribute('max'), null)
        assert.equal(await input.getAttribute('min'), '0')
      }
      await shot('settings-general')
      await page.selectOption('#bind-mode', '127.0.0.1')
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
    if (['settings/monitor', 'system/files', 'docker/containers', 'system/host'].includes(key))
      await shot(key.replace('/', '-'))
  }
  await page.click('#logout')
  await page.click('dialog .danger')
  await page.waitForSelector('.login')
  assert.equal((await ctx.request.get('/api/monitor/now')).status(), 401)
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
