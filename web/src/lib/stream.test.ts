import { afterEach, expect, test, vi } from 'vitest'
import { listen, parser, type LiveEvent } from './stream'

test.each([
  [
    'one event',
    ['id: 7\nevent: like\ndata: {"a":1}\n\n'],
    ['7 like {"a":1}'],
  ],
  [
    'split anywhere',
    ['id: 7\nevent: li', 'ke\ndata: {"a"', ':1}\n', '\n'],
    ['7 like {"a":1}'],
  ],
  ['comments are not events', [': connected\n\n: still here\n\n'], []],
  ['no id', ['event: post\ndata: {}\n\n'], [' post {}']],
  [
    'two at once',
    ['data: a\n\ndata: b\n\n'],
    [' message a', ' message b'],
  ],
  ['CRLF', ['event: post\r\ndata: x\r\n\r\n'], [' post x']],
  ['not finished yet', ['data: a\n'], []],
])('parser: %s', (_name, chunks, want) => {
  const got: string[] = []
  const parse = parser((e) => got.push(`${e.id} ${e.event} ${e.data}`))
  chunks.forEach(parse)
  expect(got).toEqual(want)
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

// 用分块数据构造流式响应
const stream = (...chunks: string[]) =>
  new Response(
    new ReadableStream({
      start(c) {
        chunks.forEach((s) => c.enqueue(new TextEncoder().encode(s)))
        c.close()
      },
    }),
  )

test('listen comes back after a break, with Last-Event-ID', async () => {
  vi.useFakeTimers()
  const answers = [
    stream('id: 41\nevent: like\ndata: {}\n\n'),
    new Response(null, { status: 502 }),
    stream('id: 42\nevent: like\ndata: {}\n\n'),
  ]
  const sent: (string | undefined)[] = []
  const fetch = vi.fn(async (_url: string, init: RequestInit) => {
    sent.push((init.headers as Record<string, string>)['Last-Event-ID'])
    return answers.shift() ?? stream()
  })
  vi.stubGlobal('fetch', fetch)
  const events: LiveEvent[] = []
  const statuses: string[] = []
  const stop = new AbortController()

  listen(
    't',
    (e) => events.push(e),
    (s) => statuses.push(s),
    stop.signal,
  )
  await vi.advanceTimersByTimeAsync(1500) // 首次等待一秒
  await vi.advanceTimersByTimeAsync(2500) // 失败后等待两秒
  stop.abort()

  expect(events.map((e) => e.id)).toEqual(['41', '42'])
  expect(statuses).toEqual(['live', 'away', 'away', 'live', 'away'])
  expect(sent.slice(0, 3)).toEqual([undefined, '41', '41'])
})

test('listen stops retrying when the server rejects the token', async () => {
  const fetch = vi
    .fn()
    .mockResolvedValue(new Response(null, { status: 401 }))
  vi.stubGlobal('fetch', fetch)
  await listen(
    'expired',
    vi.fn(),
    vi.fn(),
    new AbortController().signal,
  )
  expect(fetch).toHaveBeenCalledTimes(1)
})

test('listen refreshes token on 401 and resumes stream', async () => {
  const stop = new AbortController()
  let current = 'old-jwt'
  const source = vi.fn(async (force?: boolean) => {
    if (force) current = 'fresh-jwt'
    return current
  })
  const authHeaders: string[] = []
  const fetch = vi.fn(async (_url: string, init: RequestInit) => {
    const auth = (init.headers as Record<string, string>).Authorization
    authHeaders.push(auth)
    if (auth === 'Bearer old-jwt') {
      return new Response(null, { status: 401 })
    }
    stop.abort()
    return stream('id: 9\nevent: like\ndata: {"post_id":1}\n\n')
  })
  vi.stubGlobal('fetch', fetch)
  const events: LiveEvent[] = []

  await listen(source, (e) => events.push(e), vi.fn(), stop.signal)

  expect(authHeaders).toEqual(['Bearer old-jwt', 'Bearer fresh-jwt'])
  expect(source).toHaveBeenCalledWith(true)
  expect(events.map((e) => e.id)).toEqual(['9'])
})
