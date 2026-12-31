import { confirmAction } from './ui.js'

export const filePath = (dir, name) => (dir === '/' ? '' : dir) + '/' + name

export async function uploadSystemFile(api, path, file, mode) {
  const endpoint = '/api/system/upload?'
  const params = new URLSearchParams({ path })
  const { overwrite } = await api(endpoint + params)
  if (overwrite) {
    const confirmed = await confirmAction(
      '覆盖同名文件',
      `${path} 已存在。覆盖会替换文件内容，并保留原权限。`,
      '确认覆盖',
    )
    if (!confirmed) return false
    params.set('overwrite', overwrite)
  }
  params.set('confirm', '1')
  if (mode) params.set('mode', mode)
  await api(endpoint + params, file)
  return true
}
