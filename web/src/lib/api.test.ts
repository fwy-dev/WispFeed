import { afterEach, expect, test, vi } from 'vitest'
import {
  ApiError,
  clearSession,
  getSession,
  rejectSession,
  request,
  setSession,
  signOut,
  signOutAll,
  type Session,
} from './api'
import { getToasts } from './toast'

const future = '2099-01-01T00:00:00Z'

function makeSession(overrides: Partial<Session> = {}): Session {
  return {
    handle: 'alice',
    token: 'abc',
    expires_at: future,
    refresh_token: 'ref-1',
    refresh_expires_at: future,
    ...overrides,
  }
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  clearSession()
  localStorage.clear()
})

test('request sends the token and JSON, and reads JSON', async () => {
  setSession(makeSession())
  const fetch = vi.fn().mockResolvedValue(Response.json({ id: 1 }))
  vi.stubGlobal('fetch', fetch)

  expect(
    await request('/posts', { method: 'POST', json: { body: 'hi' } }),
  ).toEqual({ id: 1 })
  const [url, init] = fetch.mock.calls[0]
  expect(url).toBe('/api/posts')
  expect(init.headers.get('Authorization')).toBe('Bearer abc')
  expect(init.body).toBe('{"body":"hi"}')
})

test('API errors keep the status and translate the server message', async () => {
  const taken = Response.json(
    { error: 'that handle is taken' },
    {
      status: 409,
    },
  )
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(taken))

  const error: ApiError = await request<never>('/users').catch((e) => e)
  expect(error).toBeInstanceOf(ApiError)
  expect([error.status, error.message]).toEqual([
    409,
    '该用户名已被使用。',
  ])
})

test('a 429 waits for Retry-After, says so, and goes again', async () => {
  vi.useFakeTimers()
  const busy = new Response(null, {
    status: 429,
    headers: { 'Retry-After': '3' },
  })
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(busy)
    .mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)

  const done = request('/posts/1/like', { method: 'POST' })
  await vi.advanceTimersByTimeAsync(2900)
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(getToasts().map((t) => t.text)).toEqual([
    '请求过于频繁，3 秒后自动重试。',
  ])
  await vi.advanceTimersByTimeAsync(100)
  await done
  expect(fetch).toHaveBeenCalledTimes(2)
})

test('after two waits, a 429 is an error the screen shows', async () => {
  vi.useFakeTimers()
  const busy = () => new Response(null, { status: 429 })
  const fetch = vi.fn(async () => busy())
  vi.stubGlobal('fetch', fetch)

  const done = request<never>('/feed').catch((e: ApiError) => e.status)
  await vi.advanceTimersByTimeAsync(2000) // 等待两次，每次一秒
  expect(await done).toBe(429)
  expect(fetch).toHaveBeenCalledTimes(3)
})

test('obsolete and damaged sessions cannot authorize requests', () => {
  for (const raw of [
    '{"handle":"alice","token":"old-key"}',
    '{"handle":"alice","token":"jwt","expires_at":"2099-01-01T00:00:00Z"}',
    'bad-json',
  ]) {
    localStorage.setItem('feed.session', raw)
    expect(getSession()).toBeNull()
    expect(localStorage.getItem('feed.session')).toBeNull()
  }
})

test('an expired request cannot sign out a newer login', () => {
  const session = makeSession({ token: 'new' })
  setSession(session)
  rejectSession('old')
  expect(getSession()).toEqual(session)
})

test('concurrent 401 responses share a single refresh and replay once', async () => {
  setSession(makeSession({ token: 'stale', refresh_token: 'ref-old' }))
  const rotated = makeSession({
    token: 'fresh',
    refresh_token: 'ref-new',
  })
  let refreshCalls = 0
  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/refresh') {
      refreshCalls++
      expect(JSON.parse(String(init?.body))).toEqual({
        refresh_token: 'ref-old',
      })
      return Response.json({ ...rotated, id: 1 })
    }
    const auth = new Headers(init?.headers).get('Authorization')
    if (auth === 'Bearer stale') {
      return Response.json({ error: 'invalid token' }, { status: 401 })
    }
    expect(auth).toBe('Bearer fresh')
    return Response.json({ ok: url })
  })
  vi.stubGlobal('fetch', fetch)

  const [a, b] = await Promise.all([
    request<{ ok: string }>('/me'),
    request<{ ok: string }>('/feed'),
  ])
  expect(a).toEqual({ ok: '/api/me' })
  expect(b).toEqual({ ok: '/api/feed' })
  expect(refreshCalls).toBe(1)
  expect(getSession()).toEqual(rotated)
})

test('near-expiry access token refreshes proactively before calling API', async () => {
  const soon = new Date(Date.now() + 20_000).toISOString()
  setSession(makeSession({ token: 'expiring', expires_at: soon }))
  const rotated = makeSession({
    token: 'renewed',
    refresh_token: 'ref-2',
  })
  const calls: string[] = []
  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push(url)
    if (url === '/api/refresh')
      return Response.json({ ...rotated, id: 1 })
    expect(new Headers(init?.headers).get('Authorization')).toBe(
      'Bearer renewed',
    )
    return Response.json({ handle: 'alice', id: 1 })
  })
  vi.stubGlobal('fetch', fetch)

  await request('/me')
  expect(calls).toEqual(['/api/refresh', '/api/me'])
  expect(getSession()).toEqual(rotated)
})

test('failed refresh clears the session and propagates 401', async () => {
  setSession(makeSession({ token: 'stale', refresh_token: 'revoked' }))
  const fetch = vi.fn(async (url: string) => {
    if (url === '/api/refresh') {
      return Response.json(
        { error: 'invalid refresh token' },
        { status: 401 },
      )
    }
    return Response.json({ error: 'invalid token' }, { status: 401 })
  })
  vi.stubGlobal('fetch', fetch)

  const err: ApiError = await request<never>('/me').catch((e) => e)
  expect(err).toBeInstanceOf(ApiError)
  expect(err.status).toBe(401)
  expect(getSession()).toBeNull()
})

test('signOut and signOutAll revoke server sessions and clear local state', async () => {
  const fetch = vi
    .fn()
    .mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)

  setSession(makeSession({ refresh_token: 'ref-one' }))
  await signOut()
  expect(getSession()).toBeNull()
  expect(fetch).toHaveBeenCalledWith(
    '/api/logout',
    expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ refresh_token: 'ref-one' }),
    }),
  )

  setSession(makeSession({ token: 'jwt-all' }))
  expect(await signOutAll()).toBe(true)
  expect(getSession()).toBeNull()
  expect(fetch).toHaveBeenLastCalledWith(
    '/api/logout/all',
    expect.objectContaining({
      method: 'POST',
      headers: { Authorization: 'Bearer jwt-all' },
    }),
  )
})

test.each(['logout', 'switch'])(
  'late refresh cannot undo %s',
  async (action) => {
    const { refreshSession } = await import('./session')
    setSession(makeSession())
    let finish!: (res: Response) => void
    vi.stubGlobal(
      'fetch',
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            finish = resolve
          }),
      ),
    )
    const pending = refreshSession()
    const next =
      action === 'switch'
        ? makeSession({
            handle: 'bob',
            token: 'b',
            refresh_token: 'b-ref',
          })
        : null
    if (next) setSession(next)
    else clearSession()
    finish(
      Response.json(
        makeSession({ token: 'late', refresh_token: 'late-ref' }),
      ),
    )
    expect(await pending).toBeNull()
    expect(getSession()).toEqual(next)
  },
)

test('an expired refresh token does not block renewal after a new login', async () => {
  const { refreshSession } = await import('./session')
  setSession(
    makeSession({ refresh_expires_at: '2000-01-01T00:00:00Z' }),
  )
  expect(await refreshSession()).toBeNull()
  setSession(makeSession({ refresh_token: 'second' }))
  const next = makeSession({ token: 'new', refresh_token: 'rotated' })
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(next)))
  expect(await refreshSession()).toEqual(next)
})

test('a delayed write retry must never use the next account', async () => {
  vi.useFakeTimers()
  setSession(makeSession())
  const fetch = vi
    .fn()
    .mockResolvedValue(new Response(null, { status: 429 }))
  vi.stubGlobal('fetch', fetch)
  const pending = request('/posts', {
    method: 'POST',
    json: { body: 'alice' },
  }).catch((e: ApiError) => e.status)
  await vi.advanceTimersByTimeAsync(1)
  setSession(
    makeSession({ handle: 'bob', token: 'b', refresh_token: 'b-ref' }),
  )
  await vi.advanceTimersByTimeAsync(1000)
  expect(await pending).toBe(401)
  expect(fetch).toHaveBeenCalledTimes(1)
})

test.each([
  [401, 'invalid token', '登录已过期，请重新登录。'],
  [413, 'Request Entity Too Large', '文件过大，请选择较小的文件。'],
  [500, 'internal error', '服务暂时不可用，请稍后重试。'],
  [503, 'upstream unavailable', '服务暂时不可用，请稍后重试。'],
])(
  '接口错误 %i 显示中文提示并保留状态码',
  async (status, error, message) => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(Response.json({ error }, { status })),
    )
    await expect(request('/feed')).rejects.toMatchObject({
      status,
      message,
    })
  },
)

test('退出所有设备遇到断网或服务失败，仅确认本机已退出', async () => {
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockRejectedValueOnce(Error('offline'))
      .mockResolvedValueOnce(new Response(null, { status: 503 })),
  )
  for (let i = 0; i < 2; i++) {
    setSession(makeSession({ token: 'jwt-all' }))
    expect(await signOutAll()).toBe(false)
    expect(getSession()).toBeNull()
  }
})
