import {
  getSession,
  request,
  type HotPage,
  type Page,
  type Post,
} from '../../lib/api'
import {
  flushHistory,
  historySnapshot,
  kindOf,
  videoQuota,
} from './history'

export const groupSize = 5
export const recommendedKey = ['posts', 'recommended'] as const

// 两张榜的分值尺度不同，只融合排名。相同帖子优先保留最新列表的详情。
export function rank(
  latest: Post[],
  hot: Post[],
  quota: number,
  previous: Post[] = [],
  excluded = new Set<number>(),
) {
  const candidates = new Map<number, { post: Post; score: number }>()
  function add(posts: Post[], weight: number) {
    posts.forEach((post, i) => {
      if (excluded.has(post.id)) return
      const entry = candidates.get(post.id) ?? { post, score: 0 }
      entry.score += weight / (11 + i)
      candidates.set(post.id, entry)
    })
  }
  add(latest, 0.6)
  add(hot, 0.4)
  const pool = [...candidates.values()]
    .sort((a, b) => b.score - a.score || b.post.id - a.post.id)
    .map((item) => item.post)
  const result: Post[] = []
  const tail = previous.slice(
    previous.length - (previous.length % groupSize),
  )
  let videos = tail.filter((p) => kindOf(p) === 'video').length
  let author = previous.at(-1)?.handle
  while (pool.length) {
    const slot = ((previous.length + result.length) % groupSize) + 1
    if (slot === 1) videos = 0
    const wantVideo = videos < Math.round((slot * quota) / groupSize)
    const fits = (p: Post) => (kindOf(p) === 'video') === wantVideo
    const other = (p: Post) => p.handle !== author
    const chosen =
      pool.find((p) => fits(p) && other(p)) ??
      pool.find(fits) ??
      pool.find(other) ??
      pool[0]
    result.push(chosen)
    pool.splice(pool.indexOf(chosen), 1)
    author = chosen.handle
    if (kindOf(chosen) === 'video') videos++
  }
  return result
}

export type Round = {
  pages: Page[]
  seen: number[]
  quota: number
  newest: number
}

// 每轮冻结已读集合和偏好。翻页沿最新流原始游标走，不能用混排后的最后一条倒推。
export async function loadRound(
  signal: AbortSignal | undefined,
  previous?: Round,
): Promise<Round> {
  const cursor = previous?.pages.at(-1)?.next_cursor
  const local = historySnapshot()
  if (!previous) void flushHistory()
  const [latest, hot, remote] = await Promise.all([
    request<Page>(
      `/explore?limit=40${cursor ? '&cursor=' + cursor : ''}`,
      { signal },
    ),
    previous
      ? null
      : request<HotPage>('/explore/hot?limit=20', { signal }, 0).catch(
          () => null,
        ),
    previous || !getSession()
      ? null
      : request<{ post_ids: number[] }>(
          '/me/seen',
          { signal },
          0,
        ).catch(() => null),
  ])
  const seen = new Set(
    previous?.seen ?? [
      ...local.filter((r) => r.read || r.watched).map((r) => r.id),
      ...(remote?.post_ids ?? []),
    ],
  )
  const quota = previous?.quota ?? videoQuota(local)
  const prior = previous?.pages.flatMap((p) => p.posts) ?? []
  const used = new Set(prior.map((p) => p.id))
  const fresh = (p: Post) => !used.has(p.id)
  const history = latest.posts.filter(fresh)
  const trending =
    hot?.source === 'window' ? hot.posts.filter(fresh) : []
  let next = latest.next_cursor
  // 已读密集时额外找两页，避免一次请求无界向前扫描。
  const unread = new Set(
    [...history, ...trending]
      .filter((p) => !seen.has(p.id))
      .map((p) => p.id),
  )
  for (let i = 0; next && unread.size < groupSize && i < 2; i++) {
    const older = await request<Page>(
      `/explore?limit=40&cursor=${next}`,
      { signal },
    )
    for (const p of older.posts.filter(fresh)) {
      history.push(p)
      if (!seen.has(p.id)) unread.add(p.id)
    }
    next = older.next_cursor
  }
  const sorted = rank(
    history,
    trending,
    quota,
    prior.filter((p) => !seen.has(p.id)),
    seen,
  )
  const read = new Map(
    [...history, ...trending]
      .filter((p) => seen.has(p.id))
      .map((p) => [p.id, p]),
  )
  return {
    pages: [
      ...(previous?.pages ?? []),
      { posts: [...sorted, ...read.values()], next_cursor: next },
    ],
    quota,
    seen: [...seen],
    newest: previous?.newest ?? latest.posts[0]?.id ?? 0,
  }
}
