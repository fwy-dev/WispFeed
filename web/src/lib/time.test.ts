import { expect, test, vi } from 'vitest'
import { ago, month } from './time'

test('动态时间和加入月份使用简体中文', () => {
  const iso = '2026-12-10T10:00:00Z'
  vi.useFakeTimers()
  try {
    vi.setSystemTime(new Date(iso))
    expect(ago(iso)).toBe('刚刚')
    vi.advanceTimersByTime(5 * 60_000)
    expect(ago(iso)).toMatch(/^5\s*分钟前$/)
    expect(month(iso)).toBe('2026年12月')
  } finally {
    vi.useRealTimers()
  }
})
