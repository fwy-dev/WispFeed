import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
} from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import { Explore } from './Explore'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const makePost = (
  id: number,
  body: string,
  likes = 0,
  hot_score?: number,
) => ({
  id,
  handle: 'alice',
  body,
  media: [],
  created_at: '2026-12-27T12:00:00Z',
  likes,
  liked: false,
  comments: 0,
  ...(hot_score !== undefined ? { hot_score } : {}),
})

test('Explore switches between Latest, Hot snapshot pagination and Most liked dual-cursor pagination', async () => {
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
  const urls: string[] = []
  const fetch = vi.fn(async (url: string) => {
    urls.push(url)
    if (url.startsWith('/api/explore?')) {
      return Response.json({
        posts: [makePost(10, 'latest note')],
        next_cursor: null,
      })
    }
    if (url === '/api/explore/hot') {
      return Response.json({
        posts: [makePost(2, 'hot one', 3, 9)],
        as_of: 1798352400,
        next_offset: 1,
        has_more: true,
        source: 'window',
      })
    }
    if (url === '/api/explore/hot?as_of=1798352400&offset=1') {
      return Response.json({
        posts: [makePost(1, 'hot two', 1, 3)],
        as_of: 1798352400,
        next_offset: null,
        has_more: false,
        source: 'window',
      })
    }
    if (url === '/api/explore/likes') {
      return Response.json({
        posts: [makePost(5, 'top liked', 4)],
        next_cursor: { likes: 4, id: 5 },
      })
    }
    if (url === '/api/explore/likes?cursor_likes=4&cursor_id=5') {
      return Response.json({
        posts: [makePost(3, 'second liked', 4)],
        next_cursor: null,
      })
    }
    return new Response(null, { status: 404 })
  })
  vi.stubGlobal('fetch', fetch)

  render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: { queries: { retry: false } },
        })
      }
    >
      <MemoryRouter>
        <Explore />
      </MemoryRouter>
    </QueryClientProvider>,
  )

  await screen.findByText('latest note')

  // 切换到热榜并验证快照翻页参数 (as_of + offset)
  fireEvent.click(screen.getByRole('tab', { name: '热门' }))
  await screen.findByText('hot one')
  fireEvent.click(screen.getByRole('button', { name: /加载更多/ }))
  await screen.findByText('hot two')
  expect(urls).toContain('/api/explore/hot?as_of=1798352400&offset=1')

  // 切换到点赞榜并验证双字段游标翻页参数 (cursor_likes + cursor_id)
  fireEvent.click(screen.getByRole('tab', { name: '点赞榜' }))
  await screen.findByText('top liked')
  fireEvent.click(screen.getByRole('button', { name: /加载更多/ }))
  await screen.findByText('second liked')
  expect(urls).toContain(
    '/api/explore/likes?cursor_likes=4&cursor_id=5',
  )
})
