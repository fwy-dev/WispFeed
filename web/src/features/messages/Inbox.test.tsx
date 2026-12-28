import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import { clearSession, setSession } from '../../lib/api'
import { Profile } from '../profile/Profile'
import { Inbox } from './Inbox'

afterEach(() => {
  cleanup()
  clearSession()
  vi.unstubAllGlobals()
})

const bob = {
  id: 2,
  handle: 'bob',
  avatar_url: '/avatars/2/bob.png',
  bio: '喜欢摄影和记录生活。',
  joined: '2026-01-01T09:00:00Z',
  followers: 0,
  following: 0,
  posts: 0,
  followed_by_me: false,
}

function open(fetchUser: typeof fetch) {
  setSession({
    handle: 'alice',
    token: 'jwt',
    refresh_token: 'ref',
    expires_at: '2099-01-01',
    refresh_expires_at: '2099-01-08',
  })
  vi.stubGlobal('fetch', (url: string, init: RequestInit) => {
    if (url === '/api/messages?cursor=')
      return Response.json({ conversations: [], next_cursor: null })
    if (url === '/api/users/bob/posts?cursor=')
      return Response.json({ posts: [], next_cursor: null })
    return fetchUser(url, init)
  })
  const router = createMemoryRouter(
    [
      { path: '/messages', Component: Inbox },
      { path: '/u/:handle', Component: Profile },
    ],
    { initialEntries: ['/messages'] },
  )
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: 60_000, retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return router
}

function enter(name: string) {
  fireEvent.change(screen.getByRole('searchbox'), {
    target: { value: name },
  })
}
function submit() {
  fireEvent.click(screen.getByRole('button', { name: '查找' }))
}

test('提交后精确查找，点击结果进入主页，关注和取关后返回复用更新的资料', async () => {
  let following = false
  const get = vi.fn()
  const router = open(async (url, init) => {
    if (url === '/api/users/bob/follow') {
      following = init?.method === 'POST'
      return new Response(null, { status: 204 })
    }
    get(url)
    return Response.json({ ...bob, followed_by_me: following })
  })
  await screen.findByText('还没有私信')
  enter('  @bob  ')
  expect(get).not.toHaveBeenCalled()
  submit()
  await screen.findByText(bob.bio)
  expect(screen.getByAltText('@bob 的头像').getAttribute('src')).toBe(
    bob.avatar_url,
  )
  expect(screen.getByText('最近会话')).toBeTruthy()
  expect(get).toHaveBeenCalledExactlyOnceWith('/api/users/bob')
  for (const [index, label] of ['关注', '已关注'].entries()) {
    const link = screen.getByRole('link', { name: /@bob/ })
    expect(link.getAttribute('href')).toBe('/u/bob')
    fireEvent.click(link)
    const follow = await screen.findByRole<HTMLButtonElement>(
      'button',
      { name: label },
    )
    expect(
      screen.getByRole('link', { name: '私信' }).getAttribute('href'),
    ).toBe('/messages/2')
    expect(get).toHaveBeenCalledTimes(index + 1)
    fireEvent.click(follow)
    await waitFor(() => {
      expect(get).toHaveBeenCalledTimes(index + 2)
      expect(follow.disabled).toBe(false)
    })
    await act(() => router.navigate(-1))
    const result = await screen.findByRole('link', { name: /@bob/ })
    expect(result.textContent?.includes('已关注')).toBe(index === 0)
  }
})

test('区分查无此人和网络错误，允许原地重试，修改输入会清除旧结果', async () => {
  const lookup = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({ error: 'no such user' }, { status: 404 }),
    )
    .mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(Response.json(bob))
  open(lookup)
  enter('not_here')
  submit()
  await screen.findByText(/没有找到 @not_here/)
  enter('bob')
  expect(screen.queryByText(/没有找到/)).toBeNull()
  submit()
  expect((await screen.findByRole('alert')).textContent).toContain(
    '查找失败',
  )
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  await screen.findByText(bob.bio)
  expect(lookup.mock.calls.map(([url]) => url)).toEqual([
    '/api/users/not_here',
    '/api/users/bob',
    '/api/users/bob',
  ])
  enter('')
  expect(screen.queryByText('搜索结果')).toBeNull()
})

test('非法用户名不发请求，切换查找时取消上一个用户的请求', async () => {
  let signal: AbortSignal | null | undefined
  const lookup = vi.fn(
    async (url: RequestInfo | URL, init?: RequestInit) => {
      if (url === '/api/users/slow') {
        signal = init?.signal
        return new Promise<Response>((_, reject) => {
          signal?.addEventListener('abort', () =>
            reject(signal?.reason),
          )
        })
      }
      return Response.json(bob)
    },
  )
  open(lookup)
  for (const name of ['@', 'ab', 'a/b', '@@bob']) {
    enter(name)
    submit()
  }
  expect(lookup).not.toHaveBeenCalled()
  enter('slow')
  submit()
  await screen.findByText('正在查找 @slow…')
  enter('bob')
  submit()
  await screen.findByText(bob.bio)
  expect(signal?.aborted).toBe(true)
  expect(screen.queryByRole('alert')).toBeNull()
})
