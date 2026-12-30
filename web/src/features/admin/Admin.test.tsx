import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import { Admin } from './Admin'
import { AdminLink } from './AdminLink'
import { clearSession, getSession, setSession } from '../../lib/api'

afterEach(() => {
  cleanup()
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function renderAdmin() {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <AdminLink />
        <Admin />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function mount() {
  setSession({
    handle: 'alice',
    token: 'jwt',
    refresh_token: 'refresh',
    expires_at: '2099-01-01',
    refresh_expires_at: '2099-01-08',
  })
  renderAdmin()
}

const click = async (name: string) =>
  fireEvent.click(await screen.findByRole('button', { name }))
const base = { id: 2, handle: 'reader', created_at: '2026-01-01' }

test('普通账号没有管理入口，直接访问显示无权限且可切换管理员登录', async () => {
  const calls: string[] = []
  let logoutCredentials: RequestCredentials | undefined
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${path}`)
    if (path === '/api/me') {
      const auth = new Headers(init?.headers).get('Authorization')
      return auth === 'Bearer admin-jwt'
        ? Response.json({ handle: 'boss', is_admin: true })
        : Response.json({ handle: 'alice' })
    }
    if (path === '/api/admin/login') {
      const body = JSON.parse(String(init?.body)) as { handle: string }
      if (body.handle !== 'boss') {
        return Response.json(
          { error: 'admin required' },
          { status: 403 },
        )
      }
      return Response.json({
        id: 1,
        handle: 'boss',
        is_admin: true,
        token: 'admin-jwt',
        expires_at: '2099-01-01T00:00:00Z',
        refresh_token: 'admin-refresh',
        refresh_expires_at: '2099-01-08T00:00:00Z',
      })
    }
    if (path === '/api/logout') {
      logoutCredentials = init?.credentials
      return new Response(null, { status: 204 })
    }
    if (path.startsWith('/api/admin/posts')) {
      return Response.json({ posts: [], next_cursor: null })
    }
    return new Response(null, { status: 403 })
  })
  mount()
  await screen.findByText('此页面仅限管理员访问')
  expect(screen.queryByRole('link', { name: '管理后台' })).toBeNull()
  expect(screen.queryByText('删除动态')).toBeNull()
  expect(screen.queryByRole('button', { name: '动态' })).toBeNull()
  expect(calls.some((c) => c.includes('/api/admin/posts'))).toBe(false)

  // 用普通账号尝试登录后台会被拒绝
  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: 'alice' },
  })
  fireEvent.change(screen.getByLabelText('密码'), {
    target: { value: 'user-pass' },
  })
  fireEvent.click(screen.getByRole('button', { name: '登录管理后台' }))
  await screen.findByText('该账号不是管理员，无法登录管理后台。')
  expect(getSession()?.handle).toBe('alice')

  // 用管理员账号登录后台后切换会话并撤销旧会话
  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: 'boss' },
  })
  fireEvent.change(screen.getByLabelText('密码'), {
    target: { value: 'admin-pass' },
  })
  fireEvent.click(screen.getByRole('button', { name: '登录管理后台' }))
  await screen.findByText('本页暂无记录')
  expect(getSession()?.handle).toBe('boss')
  await waitFor(() => expect(calls).toContain('POST /api/logout'))
  expect(logoutCredentials).toBe('omit')
})

test('未登录访问管理后台只能登录管理员，普通用户被拒绝且不写入会话', async () => {
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    if (path === '/api/admin/login') {
      const body = JSON.parse(String(init?.body)) as { handle: string }
      if (body.handle === 'reader') {
        return Response.json(
          { error: 'admin required' },
          { status: 403 },
        )
      }
      return Response.json({
        id: 1,
        handle: 'boss',
        is_admin: true,
        token: 'admin-jwt',
        expires_at: '2099-01-01T00:00:00Z',
        refresh_token: 'admin-refresh',
        refresh_expires_at: '2099-01-08T00:00:00Z',
      })
    }
    if (path === '/api/me') {
      return Response.json({ handle: 'boss', is_admin: true })
    }
    if (path.startsWith('/api/admin/posts')) {
      return Response.json({ posts: [], next_cursor: null })
    }
    return new Response(null, { status: 404 })
  })

  renderAdmin()
  await screen.findByText('管理员登录')
  expect(screen.queryByRole('button', { name: '注册' })).toBeNull()

  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: 'reader' },
  })
  fireEvent.change(screen.getByLabelText('密码'), {
    target: { value: 'reader-pass' },
  })
  fireEvent.click(screen.getByRole('button', { name: '登录管理后台' }))
  await screen.findByText('该账号不是管理员，无法登录管理后台。')
  expect(getSession()).toBeNull()

  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: 'boss' },
  })
  fireEvent.change(screen.getByLabelText('密码'), {
    target: { value: 'boss-pass' },
  })
  fireEvent.click(screen.getByRole('button', { name: '登录管理后台' }))
  await screen.findByText('本页暂无记录')
  expect(getSession()?.handle).toBe('boss')
})

test('取消删除不写入，管理员能删除回复，按用户名查找并封禁或解封', async () => {
  const confirm = vi
    .spyOn(window, 'confirm')
    .mockReturnValueOnce(false)
    .mockReturnValue(true)
  const writes: string[] = []
  let banned = false
  let deleted = false
  const urls: string[] = []
  vi.stubGlobal('fetch', async (path: string, init: RequestInit) => {
    urls.push(path)
    if (path === '/api/admin/session-cookie') {
      return new Response(null, { status: 204 })
    }
    if (init.method) {
      writes.push(init.method + ' ' + path)
      if (path.endsWith('/ban')) banned = init.method === 'PUT'
      if (path.includes('/comments/')) deleted = true
      return new Response(null, { status: 204 })
    }
    if (path === '/api/me')
      return Response.json({ handle: 'alice', is_admin: true })
    if (path.startsWith('/api/admin/posts'))
      return Response.json({
        posts: [{ ...base, media: [], body: '示例动态' }],
        next_cursor: null,
      })
    if (path.startsWith('/api/admin/comments'))
      return Response.json({
        comments: deleted
          ? []
          : [{ ...base, post_id: 7, root_id: 1, body: '示例回复' }],
        next_cursor: null,
      })
    return Response.json({
      users: [
        {
          ...base,
          status: banned ? 'banned' : 'active',
          is_admin: false,
        },
      ],
      next_cursor: null,
    })
  })
  mount()
  await screen.findByRole('link', { name: '管理后台' })
  await click('删除动态')
  expect(confirm).toHaveBeenCalledWith(
    expect.stringContaining('无法撤销'),
  )
  expect(writes).toEqual([])
  await click('评论与回复')
  await click('删除回复')
  await screen.findByText('本页暂无记录')
  await click('用户')
  await screen.findByText('正常')
  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: '@reader' },
  })
  await click('查找')
  await waitFor(() =>
    expect(urls.some((url) => url.includes('handle=reader'))).toBe(
      true,
    ),
  )
  await click('封禁')
  await screen.findByText('已封禁')
  await click('解封')
  await screen.findByText('正常')
  expect(writes).toEqual([
    'DELETE /api/admin/comments/2',
    'PUT /api/admin/users/2/ban',
    'DELETE /api/admin/users/2/ban',
  ])
})
