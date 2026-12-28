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
import { clearSession, setSession } from '../../lib/api'
import { Notifications } from './Notifications'
import { unreadOptions } from './unread'

afterEach(() => {
  cleanup()
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

test('marks a single notification read without clearing older unread items, then marks all read', async () => {
  setSession({
    handle: 'alice',
    token: 'jwt-alice',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'ref-alice',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })

  const calls: string[] = []
  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push(`${init?.method ?? 'GET'} ${url}`)
    if (url.startsWith('/api/notifications?')) {
      return Response.json({
        notifications: [
          {
            id: 100,
            kind: 'mention',
            actor: 'bob',
            post_id: 1,
            comment_id: 9,
            comment_body: 'hey @alice',
            created_at: '2026-12-27T12:00:00Z',
            unread: true,
            body: 'post',
          },
          {
            id: 75,
            kind: 'like',
            actor: 'dave',
            actor_count: 3,
            recent_actors: ['dave', 'carol', 'bob'],
            post_id: 1,
            created_at: '2026-12-27T11:30:00Z',
            unread: false,
            body: 'viral clip',
          },
          {
            id: 50,
            kind: 'follow',
            actor: 'carol',
            created_at: '2026-12-27T11:00:00Z',
            unread: true,
            body: '',
          },
        ],
        next_cursor: null,
      })
    }
    return new Response(null, { status: 204 })
  })
  vi.stubGlobal('fetch', fetch)

  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(unreadOptions.queryKey, 2)

  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Notifications />
      </MemoryRouter>
    </QueryClientProvider>,
  )

  await screen.findByText('hey @alice')
  expect(screen.getByText(/等 3 人赞了你的动态/)).toBeTruthy()
  expect(screen.getByText(/关注了你/)).toBeTruthy()
  expect(screen.getByText(/在评论中提到了你/)).toBeTruthy()

  // 逐条已读第 100 条：保留第 50 条仍未读，未读数从 2 降到 1
  fireEvent.click(
    screen.getByRole('button', { name: '将通知 100 标为已读' }),
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('button', {
        name: '将通知 100 标为已读',
      }),
    ).toBeNull(),
  )
  expect(
    screen.getByRole('button', { name: '将通知 50 标为已读' }),
  ).toBeTruthy()
  expect(client.getQueryData(unreadOptions.queryKey)).toBe(1)

  // 全部已读
  fireEvent.click(screen.getByRole('button', { name: '全部标为已读' }))
  await waitFor(() =>
    expect(client.getQueryData(unreadOptions.queryKey)).toBe(0),
  )
  expect(calls).toContain('PUT /api/notifications/100/read')
  expect(calls).toContain('POST /api/notifications/read')
})
