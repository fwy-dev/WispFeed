import { expect, test } from 'vitest'
import {
  capUnread,
  formatUnread,
  MAX_UNREAD,
  UNREAD_CAP,
} from './unread'

test('unread count caps at 99+ and clamps invalid values', () => {
  expect(UNREAD_CAP).toBe(99)
  expect(MAX_UNREAD).toBe(100)
  expect(capUnread(-1)).toBe(0)
  expect(capUnread(Number.NaN)).toBe(0)
  expect(capUnread(0)).toBe(0)
  expect(capUnread(99)).toBe(99)
  expect(capUnread(100)).toBe(100)
  expect(capUnread(250)).toBe(100)

  expect(formatUnread(0)).toBe('0')
  expect(formatUnread(1)).toBe('1')
  expect(formatUnread(99)).toBe('99')
  expect(formatUnread(100)).toBe('99+')
  expect(formatUnread(500)).toBe('99+')
})
