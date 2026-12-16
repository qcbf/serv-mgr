const hints = {
  400: '请求格式有误，请刷新页面后重试。',
  401: '需要登录，请检查面板会话或代理认证。',
  403: '访问被拒绝，请检查登录状态、反向代理的 Host 设置和访问规则。',
  404: '未找到接口，请确认前后端版本一致，并检查 /api/ 代理路径。',
  405: '请求方法不受支持，请检查代理是否允许此请求。',
  408: '接收请求超时，请检查网络和代理超时设置。',
  413: '请求体超过上限。使用 Nginx 时请检查面板站点的 client_max_body_size。',
  429: '请求过于频繁，请稍后重试。',
  500: '服务器处理请求失败，请查看面板及代理错误日志。',
  502: '网关未收到有效响应。面板可能正在重启，请检查服务状态和代理上游地址。',
  503: '服务暂时不可用，请检查面板和反向代理是否正常运行。',
  504: '网关等待面板响应超时，请检查服务状态和代理读取超时设置。',
  507: '存储空间不足，请检查磁盘空间和配额。',
}

// Show the endpoint, never query values, credentials or raw proxy pages.
export async function request(path, opts = {}, decode) {
  const endpoint = (opts.method || 'GET') + ' ' + path.split('?')[0]
  let res
  function failure(message, uncertain = false) {
    const code = res ? 'HTTP ' + res.status + ' · ' : ''
    return Object.assign(Error(`${message}（${code}${endpoint}）`), { status: res?.status, uncertain })
  }
  try {
    res = await fetch(path, { credentials: 'same-origin', cache: 'no-store', ...opts })
  } catch (err) {
    if (err.name === 'TimeoutError') throw failure('请求超时，请检查面板和代理连接。', true)
    if (err.name === 'AbortError') throw failure('请求已取消。', true)
    throw failure('未收到 HTTP 响应，请检查网络、面板服务和代理连接。', true)
  }
  const type = res.headers.get('Content-Type')?.split(';')[0].trim().toLowerCase()
  if (res.ok && decode && type === 'application/zip') {
    try {
      return await decode(res)
    } catch {
      throw failure('无法读取监控历史 ZIP，响应可能不完整或已损坏。')
    }
  }
  let body
  try {
    body = (await res.text()).trim()
  } catch {
    throw failure('读取响应时连接中断，请检查代理和面板日志。', true)
  }
  let result
  try {
    result = JSON.parse(body)
  } catch {
    const html = type === 'text/html' || body.startsWith('<')
    let detail = !body ? '响应体为空。' : html ? '收到 HTML 页面。' : '响应不是有效的 JSON。'
    if (!res.ok && !html && type === 'text/plain' && body) detail = body.slice(0, 240)
    const hint = res.redirected
      ? '请求被重定向，请检查代理登录和跳转规则。'
      : hints[res.status] || '请检查反向代理的 /api/ 转发规则和服务日志。'
    throw failure(hint + detail, res.ok || res.status >= 500)
  }
  if (!res.ok) {
    const reason = result?.error || result?.message
    const err = failure(typeof reason === 'string' ? reason : hints[res.status] || '服务器拒绝了请求。')
    err.sessionExpired = res.status === 401 && reason === '登录已过期'
    throw err
  }
  return result
}
