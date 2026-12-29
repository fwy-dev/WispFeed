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
import { clearSession, setSession } from '../../lib/api'

afterEach(() => {
  cleanup()
  clearSession()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function mount() {
  setSession({
    handle: 'alice',
    token: 'jwt',
    refresh_token: 'refresh',
    expires_at: '2099-01-01',
    refresh_expires_at: '2099-01-08',
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <AdminLink />
        <Admin />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const click = async (name: string) =>
  fireEvent.click(await screen.findByRole('button', { name }))
const base = { id: 2, handle: 'reader', created_at: '2026-01-01' }

test('普通账号没有管理入口，直接访问显示无权限', async () => {
  vi.stubGlobal('fetch', async (path: string) =>
    path === '/api/me'
      ? Response.json({ handle: 'alice' })
      : new Response(null, { status: 403 }),
  )
  mount()
  await screen.findByText('此页面仅限管理员访问')
  expect(screen.queryByRole('link', { name: '管理后台' })).toBeNull()
  expect(screen.queryByText('删除动态')).toBeNull()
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
