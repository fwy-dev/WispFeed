import { getSession, request, type Post } from '../../lib/api'

export type Kind = 'text' | 'video'
export type Reading = {
  id: number
  kind: Kind
  exposed?: boolean
  deep?: boolean
  read?: boolean
  watched?: boolean
  time: number
}

export function kindOf(post: Post): Kind {
  return post.media[0]?.media_type === 'video' ? 'video' : 'text'
}

type Signal = 'exposed' | 'read' | 'watched' | 'deep'
const key = 'feed.readHistory'
const week = 7 * 24 * 3600 * 1000
let owner: string | undefined
let records: Reading[] = []
let pending = new Set<number>()
let timer: number | undefined

export function clearReadHistory() {
  window.clearTimeout(timer)
  timer = undefined
  pending = new Set()
  records = []
  owner = undefined
  try {
    sessionStorage.removeItem(key)
  } catch {
    /* 禁用存储时只保留内存记录 */
  }
}

export function historySnapshot() {
  const handle = getSession()?.handle ?? ''
  if (owner !== handle) {
    window.clearTimeout(timer)
    timer = undefined
    pending = new Set()
    records = []
    owner = handle
    try {
      const saved = JSON.parse(sessionStorage.getItem(key) ?? 'null')
      if (saved?.owner === owner && Array.isArray(saved.records)) {
        records = saved.records
          .filter(
            (r: Reading) =>
              Number.isSafeInteger(r?.id) &&
              r.id > 0 &&
              (r.kind === 'video' || r.kind === 'text'),
          )
          .slice(-200)
      }
    } catch {
      /* 损坏的记录不影响浏览 */
    }
  }
  return records.filter((r) => r.time > Date.now() - week)
}

// 本地立即生效。只上报已读 ID，兴趣信号保留在当前标签页。
export function record(post: Post, signal: Signal) {
  const list = historySnapshot()
  const old = list.find((r) => r.id === post.id)
  if (old?.[signal]) return
  const next: Reading = {
    id: post.id,
    kind: kindOf(post),
    ...old,
    time: Date.now(),
    [signal]: true,
  }
  if (signal === 'deep') {
    next.exposed = true
    next.read = true
  }
  records = [...list.filter((r) => r.id !== post.id), next].slice(-200)
  try {
    sessionStorage.setItem(key, JSON.stringify({ owner, records }))
  } catch {
    /* 内存仍可用 */
  }
  if (
    owner &&
    (next.read || next.watched) &&
    !(old?.read || old?.watched)
  ) {
    pending.add(post.id)
    if (pending.size >= 20) void flushHistory()
    else if (timer === undefined)
      timer = window.setTimeout(flushHistory, 3000)
  }
}

export async function flushHistory() {
  window.clearTimeout(timer)
  timer = undefined
  if (!owner || getSession()?.handle !== owner || !pending.size) return
  const queue = pending
  const ids = [...queue].slice(0, 50)
  for (const id of ids) queue.delete(id)
  try {
    await request(
      '/me/seen',
      { method: 'POST', json: { post_ids: ids }, keepalive: true },
      0,
    )
    if (queue === pending && queue.size) void flushHistory()
  } catch {
    // 等下一次浏览或刷新再试，网络异常时不循环重发。
    if (queue === pending && owner === getSession()?.handle) {
      for (const id of ids) if (queue.size < 200) queue.add(id)
    }
  }
}

export function videoQuota(records: Reading[]) {
  const impressions = { text: 0, video: 0 }
  const deep = { text: 0, video: 0 }
  for (const item of records) {
    if (!item.exposed) continue
    impressions[item.kind]++
    if (item.deep) deep[item.kind]++
  }
  if (Math.min(impressions.text, impressions.video) < 5) return 2
  const rate = (kind: Kind) =>
    (deep[kind] + 2) / (impressions[kind] + 4)
  return Math.max(
    1,
    Math.min(4, Math.round(2 + 3 * (rate('video') - rate('text')))),
  )
}
