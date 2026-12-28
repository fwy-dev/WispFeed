import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import {
  clearSession,
  setSession,
  type CommentItem,
  type Post,
} from '../../lib/api'
import { PostItem } from '../feed/PostItem'

const post: Post = {
  id: 10,
  handle: 'alice',
  body: 'hello comments',
  media: [],
  created_at: '2026-12-27T10:00:00Z',
  likes: 1,
  liked: false,
  comments: 2,
}

afterEach(() => {
  cleanup()
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

function renderPost() {
  return render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: { queries: { retry: false } },
        })
      }
    >
      <MemoryRouter initialEntries={['/explore']}>
        <Routes>
          <Route path="/explore" element={<PostItem post={post} />} />
          <Route path="/welcome" element={<p>Welcome page</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

test('comment, reply to a reply, and delete comment flow', async () => {
  setSession({
    handle: 'bob',
    token: 'jwt-bob',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'ref-bob',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })

  const rootComment: CommentItem = {
    id: 1,
    post_id: 10,
    handle: 'bob',
    body: 'first comment',
    reply_count: 1,
    can_delete: true,
    created_at: '2026-12-27T10:01:00Z',
  }
  const childReply: CommentItem = {
    id: 2,
    post_id: 10,
    root_id: 1,
    parent_id: 1,
    reply_to: 'bob',
    handle: 'carol',
    body: 'nice take',
    reply_count: 0,
    can_delete: false,
    created_at: '2026-12-27T10:02:00Z',
  }
  const secondReply: CommentItem = {
    id: 3,
    post_id: 10,
    root_id: 1,
    parent_id: 2,
    reply_to: 'carol',
    handle: 'bob',
    body: 'thanks carol',
    reply_count: 0,
    can_delete: true,
    created_at: '2026-12-27T10:03:00Z',
  }

  let roots = [rootComment]
  let replies = [childReply]
  const deletedIDs: number[] = []
  const createdPayloads: unknown[] = []

  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    if (url.startsWith('/api/posts/10/comments') && method === 'GET') {
      return Response.json({ comments: roots, next_cursor: null })
    }
    if (url.startsWith('/api/comments/1/replies') && method === 'GET') {
      return Response.json({ comments: replies, next_cursor: null })
    }
    if (url === '/api/posts/10/comments' && method === 'POST') {
      const payload = JSON.parse(String(init?.body))
      createdPayloads.push(payload)
      replies = [...replies, secondReply]
      roots = [{ ...rootComment, reply_count: 2 }]
      return Response.json(secondReply, { status: 201 })
    }
    if (url.startsWith('/api/comments/') && method === 'DELETE') {
      const id = Number(url.split('/').pop())
      deletedIDs.push(id)
      replies = replies.filter((r) => r.id !== id)
      roots = roots.filter((r) => r.id !== id)
      return new Response(null, { status: 204 })
    }
    return new Response(null, { status: 404 })
  })
  vi.stubGlobal('fetch', fetch)

  renderPost()
  fireEvent.click(screen.getByRole('button', { name: /评论/ }))
  await screen.findByText('first comment')

  // 展开二级回复并针对 carol 的回复继续回复
  fireEvent.click(screen.getByText('查看 1 条回复'))
  await screen.findByText('nice take')
  const replyButtons = screen.getAllByText('回复')
  fireEvent.click(replyButtons[1])
  expect(screen.getByText('正在回复 @carol')).toBeTruthy()

  const input = screen.getByLabelText('回复 @carol')
  fireEvent.change(input, {
    target: { value: 'thanks carol' },
  })
  fireEvent.submit(input.closest('form')!)
  await screen.findByText('thanks carol')
  expect(createdPayloads).toEqual([
    { body: 'thanks carol', parent_id: 2 },
  ])

  // 删除刚发布的回复
  fireEvent.click(screen.getByRole('button', { name: '删除评论 3' }))
  await waitFor(() => expect(deletedIDs).toEqual([3]))
})

test('guest can view comments and is guided to sign in on reply', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () =>
      Response.json({
        comments: [
          {
            id: 1,
            post_id: 10,
            handle: 'alice',
            body: 'guest visible comment',
            reply_count: 0,
            can_delete: false,
            created_at: '2026-12-27T10:01:00Z',
          },
        ],
        next_cursor: null,
      }),
    ),
  )

  renderPost()
  fireEvent.click(screen.getByRole('button', { name: /评论/ }))
  await screen.findByText('guest visible comment')
  fireEvent.click(screen.getByText('回复'))
  await screen.findByText('Welcome page')
})
