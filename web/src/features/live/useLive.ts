import { queryOptions, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import {
  ensureFreshToken,
  getSession,
  refreshSession,
  useSession,
} from '../../lib/api'
import { listen, type LiveEvent, type Status } from '../../lib/stream'
import { toast } from '../../lib/toast'
import { updatePost } from '../feed/posts'
import { unreadOptions } from '../notifications/unread'

// 缓存实时收到的新帖 ID，点击顶部提示后清空
export const freshOptions = queryOptions<number[]>({
  queryKey: ['fresh'],
  queryFn: () => [],
  staleTime: Infinity,
})

type News = { actor?: string; post_id: number }

// 仅在登录态维护一条实时连接；令牌临近过期或收到 401 时自动刷新续连。
export function useLive() {
  const client = useQueryClient()
  const handle = useSession()?.handle ?? null
  const [status, setStatus] = useState<Status>('away')

  useEffect(() => {
    if (!handle) return

    // 未读数按通知行计算。多次点赞可以折叠成一行，重连还可能补发旧事件。
    // 在固定时间窗内合并刷新，持续有事件时也能定期对齐服务端计数。
    let timer: number | undefined
    function syncNotifications() {
      if (timer !== undefined) return
      timer = window.setTimeout(() => {
        timer = undefined
        client.invalidateQueries({ queryKey: unreadOptions.queryKey })
        client.invalidateQueries({ queryKey: ['notifications'] })
      }, 250)
    }

    // 私信事件只触发账号内的重查，绝不改变通知游标或未读通知数。
    let dmTimer: number | undefined
    function syncMessages() {
      if (dmTimer !== undefined) return
      dmTimer = window.setTimeout(() => {
        dmTimer = undefined
        client.invalidateQueries({ queryKey: ['messages'] })
      }, 150)
    }
    function onEvent(e: LiveEvent) {
      if (e.event === 'dm' || e.event === 'dm_permission') {
        syncMessages()
        return
      }
      if (e.event !== 'post') syncNotifications()
      const { actor, post_id: id }: News = JSON.parse(e.data)
      if (e.event === 'post') {
        client.setQueryData(freshOptions.queryKey, (ids = []) =>
          ids.includes(id) ? ids : [...ids, id],
        )
      }
      if (e.event === 'like') {
        toast(`@${actor} 赞了你的动态`)
        updatePost(client, id, (p) => ({ ...p, likes: p.likes + 1 }))
      }
      if (
        e.event === 'comment' ||
        e.event === 'reply' ||
        e.event === 'mention'
      ) {
        toast(
          e.event === 'reply'
            ? `@${actor} 回复了你的评论`
            : e.event === 'mention'
              ? `@${actor} 在评论中提到了你`
              : `@${actor} 评论了你的动态`,
        )
        if (e.event !== 'mention') {
          updatePost(client, id, (p) => ({
            ...p,
            comments: (p.comments ?? 0) + 1,
          }))
        }
        client.invalidateQueries({ queryKey: ['comments', id] })
      }
      if (e.event === 'follow') {
        toast(`@${actor} 关注了你`)
      }
    }

    const stop = new AbortController()
    listen(
      async (force) => {
        if (force) {
          const next = await refreshSession(getSession()?.token)
          return next?.token ?? null
        }
        return ensureFreshToken()
      },
      onEvent,
      (state) => {
        setStatus(state)
        if (state === 'live') {
          syncNotifications()
          syncMessages()
        }
      },
      stop.signal,
    )
    return () => {
      stop.abort()
      window.clearTimeout(timer)
      window.clearTimeout(dmTimer)
    }
  }, [client, handle])

  return handle ? status : 'away'
}
