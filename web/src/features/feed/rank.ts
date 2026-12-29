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

const latestLimit = 40
const hotLimit = 20
const maxExtraPages = 2
const rrf = { k: 10, latestWeight: 0.6, hotWeight: 0.4 }

export const groupSize = 5
export const recommendedKey = ['posts', 'recommended'] as const

// 两张榜的分值尺度不同，只融合排名。相同帖子优先保留最新列表的详情。
function mergeByRank(
  latest: Post[],
  hot: Post[],
  excluded: Set<number>,
) {
  const candidates = new Map<number, { post: Post; score: number }>()
  function add(posts: Post[], weight: number) {
    posts.forEach((post, i) => {
      if (excluded.has(post.id)) return
      const entry = candidates.get(post.id) ?? { post, score: 0 }
      const position = i + 1
      entry.score += weight / (rrf.k + position)
      candidates.set(post.id, entry)
    })
  }
  add(latest, rrf.latestWeight)
  add(hot, rrf.hotWeight)
  return [...candidates.values()]
    .sort((a, b) => b.score - a.score || b.post.id - a.post.id)
    .map((item) => item.post)
}

// 每组按目标比例穿插视频，同类型中优先选择不同作者。候选不足时允许补位。
export function rank(
  latest: Post[],
  hot: Post[],
  quota: number,
  previous: Post[] = [],
  excluded = new Set<number>(),
) {
  const pool = mergeByRank(latest, hot, excluded)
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

function fetchLatest(
  cursor: number | null | undefined,
  signal?: AbortSignal,
) {
  const page = cursor ? '&cursor=' + cursor : ''
  return request<Page>(`/explore?limit=${latestLimit}${page}`, {
    signal,
  })
}

// 首屏并行读取，热榜和远端已读失败时仍能展示最新流。
async function startRound(signal?: AbortSignal) {
  const local = historySnapshot()
  void flushHistory()
  const [latest, hot, remote] = await Promise.all([
    fetchLatest(null, signal),
    request<HotPage>(
      `/explore/hot?limit=${hotLimit}&window_only=1`,
      { signal },
      0,
    ).catch(() => null),
    getSession()
      ? request<{ post_ids: number[] }>(
          '/me/seen',
          { signal },
          0,
        ).catch(() => null)
      : null,
  ])
  const seen = new Set([
    ...local.filter((r) => r.read || r.watched).map((r) => r.id),
    ...(remote?.post_ids ?? []),
  ])
  return {
    latest,
    trending: hot?.source === 'window' ? hot.posts : [],
    seen,
    quota: videoQuota(local),
  }
}

// 已读密集时最多补两页。翻页始终使用最新流的原始游标。
async function collectCandidates(
  latest: Page,
  trending: Post[],
  used: Set<number>,
  seen: Set<number>,
  signal?: AbortSignal,
) {
  const fresh = (p: Post) => !used.has(p.id)
  const recent = latest.posts.filter(fresh)
  const unread = new Set(
    [...recent, ...trending]
      .filter((p) => !seen.has(p.id))
      .map((p) => p.id),
  )
  let next = latest.next_cursor
  for (
    let i = 0;
    next && unread.size < groupSize && i < maxExtraPages;
    i++
  ) {
    const older = await fetchLatest(next, signal)
    for (const p of older.posts.filter(fresh)) {
      recent.push(p)
      if (!seen.has(p.id)) unread.add(p.id)
    }
    next = older.next_cursor
  }
  return { recent, next }
}

// 同一轮追加页面时保留已有顺序、已读集合和视频配额。
export async function loadRound(
  signal: AbortSignal | undefined,
  previous?: Round,
): Promise<Round> {
  const { latest, trending, seen, quota } = previous
    ? {
        latest: await fetchLatest(
          previous.pages.at(-1)?.next_cursor,
          signal,
        ),
        trending: [],
        seen: new Set(previous.seen),
        quota: previous.quota,
      }
    : await startRound(signal)

  const prior = previous?.pages.flatMap((p) => p.posts) ?? []
  const used = new Set(prior.map((p) => p.id))
  const { recent, next } = await collectCandidates(
    latest,
    trending,
    used,
    seen,
    signal,
  )
  const sorted = rank(
    recent,
    trending,
    quota,
    prior.filter((p) => !seen.has(p.id)),
    seen,
  )
  const read = new Map(
    [...recent, ...trending]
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
