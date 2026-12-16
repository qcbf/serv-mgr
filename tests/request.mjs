import assert from 'node:assert/strict'
import test from 'node:test'
import { request } from '../web/request.js'

const path = '/api/update?confirm=1&id=private-value'
const opts = { method: 'POST' }
test('proxy responses show status and actionable advice without raw pages or query parameters', async (t) => {
  for (const [status, body, expected] of [
    [413, '<html>private-value</html>', 'client_max_body_size'],
    [502, '<html>private-value</html>', '上游地址'],
    [504, '', '超时'],
    [200, '', '响应体为空'],
    [200, '<html>private-value</html>', 'HTML'],
  ]) {
    t.mock.method(
      globalThis,
      'fetch',
      async () => new Response(body, { status, headers: { 'Content-Type': 'text/html' } }),
    )
    await assert.rejects(request(path, opts), (err) => {
      assert.equal(err.status, status)
      assert.ok(err.message.includes(expected))
      assert.ok(err.message.includes('HTTP ' + status + ' · POST /api/update'))
      assert.doesNotMatch(err.message, /private-value|<html>/)
      return true
    })
    t.mock.restoreAll()
  }
})

test('retain API errors, network failures and compressed history diagnostics', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () =>
    Response.json({ error: 'ZIP 根目录缺少 serv-mgr' }, { status: 400 }),
  )
  await assert.rejects(request(path, opts), /根目录缺少 serv-mgr.*HTTP 400/)
  fetch.mock.mockImplementation(async () => {
    throw new TypeError('Failed to fetch')
  })
  await assert.rejects(request(path, opts), /未收到 HTTP 响应.*POST \/api\/update/)
  fetch.mock.mockImplementation(
    async () => new Response('bad zip', { headers: { 'Content-Type': 'application/zip' } }),
  )
  await assert.rejects(
    request('/api/monitor/history', {}, () => {
      throw Error('corrupt')
    }),
    /监控历史 ZIP/,
  )
  fetch.mock.mockImplementation(async () => Response.json({ version: '1.0.0' }))
  assert.deepEqual(await request('/api/update'), { version: '1.0.0' })
})
