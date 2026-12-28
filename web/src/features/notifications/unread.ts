import { queryOptions } from '@tanstack/react-query'
import { request, type UnreadCount } from '../../lib/api'

export const UNREAD_CAP = 99
export const MAX_UNREAD = UNREAD_CAP + 1

// 将未读计数封顶在 100（代表超过 99 条）
export function capUnread(n: number) {
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.min(Math.trunc(n), MAX_UNREAD)
}

// 超过 99 时统一显示 99+
export function formatUnread(n: number) {
  const capped = capUnread(n)
  return capped > UNREAD_CAP ? `${UNREAD_CAP}+` : String(capped)
}

// 首次读取未读数，此后根据事件和已读操作更新
export const unreadOptions = queryOptions({
  queryKey: ['unread'],
  queryFn: () =>
    request<UnreadCount>('/notifications/unread').then((r) =>
      capUnread(r.unread),
    ),
  staleTime: Infinity,
})
