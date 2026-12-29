import { afterEach, expect, test, vi } from 'vitest'
import { clearSession, setSession, type Post } from '../../lib/api'
import {
  clearReadHistory,
  flushHistory,
  historySnapshot,
  record,
  videoQuota,
  type Reading,
} from './history'
import { loadRound, rank } from './rank'
import { coverage } from './attention'

function post(id: number, video = false, handle = 'u' + id): Post {
  return {
    id,
    handle,
    body: 'post' + id,
    created_at: '2026-01-01',
    likes: 0,
    liked: false,
    media: video
      ? [
          {
            media_id: id,
            position: 0,
            size_bytes: 10,
            media_type: 'video',
            url: '/media/' + id,
          },
        ]
      : [],
  }
}
function login(handle: string) {
  setSession({
    handle,
    token: 'tok',
    refresh_token: 'ref',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_expires_at: '2099-02-01T00:00:00Z',
  })
}
afterEach(() => {
  clearReadHistory()
  clearSession()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

test('新用户每五条目标两条视频，图文、视频偏好跟随有效曝光变化', () => {
  const samples = (v: number, t: number): Reading[] =>
    Array.from({ length: 20 }, (_, i) => ({
      id: i + 1,
      kind: i < 10 ? 'video' : 'text',
      exposed: true,
      deep: i < 10 ? i < v : i - 10 < t,
      time: Date.now(),
    }))
  expect(videoQuota([])).toBe(2)
  expect(videoQuota(samples(9, 0).slice(0, 11))).toBe(2)
  expect(videoQuota(samples(8, 2))).toBe(3)
  expect(videoQuota(samples(2, 8))).toBe(1)
  const list = Array.from({ length: 20 }, (_, i) =>
    post(20 - i, i % 2 === 0),
  )
  for (const n of [1, 2, 3, 4]) {
    const result = rank(list, [], n)
    expect(
      result.slice(0, 5).filter((p) => p.media.length),
    ).toHaveLength(n)
    expect(
      result.slice(5, 10).filter((p) => p.media.length),
    ).toHaveLength(n)
    expect(new Set(result.map((p) => p.id)).size).toBe(20)
  }
})
test('两榜融合保留新鲜详情，按作者打散且不丢弃被推迟的帖子', () => {
  const a = post(4, false, 'a'),
    b = post(3, false, 'a'),
    c = post(2, false, 'b')
  expect(rank([a, b, c], [], 2).map((p) => p.id)).toEqual([4, 2, 3])
  expect(rank([a, b, c], [{ ...b, body: '旧内容' }], 2)).toEqual([
    b,
    c,
    a,
  ])
  expect(rank([a, b], [], 2)).toEqual([a, b])
  expect(rank([a, c], [], 2, [b])).toEqual([c, a])
})
test('合并同一视频不同播放区间，拖动留下的空白以及循环片段不计时', () => {
  const played = coverage()
  expect(played(0, 1)).toBe(1)
  expect(played(8, 9)).toBe(2)
  expect(played(0, 1)).toBe(2)
  expect(played(0.5, 1.5)).toBe(2.5)
  expect(played(1, 8)).toBe(9)
})
test('批量上报去重，临时故障保留记录，切换账号后不重发前一个人的记录', async () => {
  login('alice')
  const fetch = vi
    .fn()
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)
  record(post(1), 'exposed')
  record(post(2), 'read')
  record(post(2), 'deep')
  record(post(3, true), 'watched')
  expect(historySnapshot().length).toBe(3)
  await flushHistory()
  await flushHistory()
  expect(fetch).toHaveBeenCalledTimes(2)
  for (const [url, init] of fetch.mock.calls) {
    expect(url).toBe('/api/me/seen')
    expect(JSON.parse(init.body).post_ids).toEqual([2, 3])
  }
  record(post(4), 'read')
  login('bob')
  expect(historySnapshot()).toHaveLength(0)
  await flushHistory()
  expect(fetch).toHaveBeenCalledTimes(2)
})
test('游客只保留最近 200 条，七天后过期', () => {
  vi.useFakeTimers()
  for (let i = 1; i <= 205; i++) record(post(i), 'read')
  expect(historySnapshot().length).toBe(200)
  expect(historySnapshot()[0].id).toBe(6)
  vi.advanceTimersByTime(7 * 86400000)
  expect(historySnapshot()).toHaveLength(0)
})
test('翻页沿最新榜游标前进，冻结本轮已读，排除热榜重复并限制补页次数', async () => {
  login('alice')
  const fetch = vi.fn(async (path: string) => {
    if (path === '/api/me/seen')
      return Response.json({ post_ids: [10, 9] })
    if (path.includes('/hot'))
      return Response.json({
        source: 'window',
        posts: [post(7), post(10)],
      })
    const cursor = Number(
      new URL(path, 'http://localhost').searchParams.get('cursor') ??
        11,
    )
    return Response.json({
      posts: [post(cursor - 1)],
      next_cursor: cursor - 1,
    })
  })
  vi.stubGlobal('fetch', fetch)
  const first = await loadRound(undefined)
  expect(fetch).toHaveBeenCalledWith(
    '/api/explore/hot?limit=20&window_only=1',
    expect.anything(),
  )
  expect(first.pages[0].next_cursor).toBe(8)
  expect(first.seen).toEqual([10, 9])
  expect(first.pages[0].posts.map((p) => p.id)).toEqual([8, 7, 10, 9])
  record(post(6), 'read')
  const next = await loadRound(undefined, first)
  expect(next.pages[1].posts.map((p) => p.id)).toEqual([6, 5])
  expect(
    fetch.mock.calls.filter(([url]) => url.includes('hot')),
  ).toHaveLength(1)
  expect(
    fetch.mock.calls.filter(([url]) => url.includes('seen')),
  ).toHaveLength(1)
})
test('热榜或已读服务不可用时保留最新流与本地历史', async () => {
  login('bob')
  record(post(5), 'read')
  vi.stubGlobal(
    'fetch',
    vi.fn(async (path: string) =>
      path.startsWith('/api/explore?')
        ? Response.json({
            posts: [post(5), post(4)],
            next_cursor: null,
          })
        : new Response(null, { status: 503 }),
    ),
  )
  const round = await loadRound(undefined)
  expect(round.seen).toEqual([5])
  expect(round.pages[0].posts.map((p) => p.id)).toEqual([4, 5])
})

test('两页只有七条图文时，第二页用视频补齐剩余位置', () => {
  const list = Array.from({ length: 15 }, (_, i) =>
    post(15 - i, i % 2 === 0),
  )
  const result = rank(list, [], 1)
  expect(
    result.slice(5, 10).filter((p) => p.media.length),
  ).toHaveLength(2)
  expect(new Set(result.map((p) => p.id)).size).toBe(15)
})
