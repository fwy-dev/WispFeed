const format = new Intl.RelativeTimeFormat('zh-CN', { style: 'short' })
const units = [
  ['year', 31_536_000],
  ['month', 2_592_000],
  ['day', 86_400],
  ['hour', 3_600],
  ['minute', 60],
] as const

// 将时间转换为相对时间描述
export function ago(iso: string) {
  const seconds = (Date.parse(iso) - Date.now()) / 1000
  for (const [unit, size] of units) {
    if (-seconds >= size) {
      return format.format(Math.round(seconds / size), unit)
    }
  }
  return '刚刚'
}

export const month = (iso: string) =>
  new Date(iso).toLocaleDateString('zh-CN', {
    month: 'long',
    year: 'numeric',
  })
