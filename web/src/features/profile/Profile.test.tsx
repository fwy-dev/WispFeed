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
import { clearSession, getSession, setSession } from '../../lib/api'
import { Profile } from './Profile'

afterEach(() => {
  cleanup()
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

test('owner can upload/remove avatar, edit bio and rename handle', async () => {
  setSession({
    handle: 'alice',
    token: 'jwt-alice',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'ref-alice',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })

  let profile = {
    handle: 'alice',
    bio: 'initial bio',
    avatar_url: '',
    joined: '2026-12-01T00:00:00Z',
    followers: 1,
    following: 2,
    posts: 0,
    followed_by_me: false,
  }

  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    if (url.endsWith('/posts?cursor=')) {
      return Response.json({ posts: [], next_cursor: null })
    }
    if (url === `/api/users/${profile.handle}` && method === 'GET') {
      return Response.json(profile)
    }
    if (url === '/api/me/avatar' && method === 'POST') {
      expect(init?.body).toBeInstanceOf(FormData)
      profile = { ...profile, avatar_url: '/avatars/1/pic.png' }
      return Response.json({
        id: 1,
        handle: profile.handle,
        bio: profile.bio,
        avatar_url: profile.avatar_url,
      })
    }
    if (url === '/api/me/avatar' && method === 'DELETE') {
      profile = { ...profile, avatar_url: '' }
      return Response.json({
        id: 1,
        handle: profile.handle,
        bio: profile.bio,
      })
    }
    if (url === '/api/me/password' && method === 'POST') {
      const body = JSON.parse(String(init?.body))
      expect(body).toEqual({
        old_password: 'old pass',
        new_password: 'new pass',
      })
      return Response.json({
        id: 1,
        handle: profile.handle,
        token: 'jwt-rotated',
        expires_at: '2099-01-01T00:00:00Z',
        refresh_token: 'ref-rotated',
        refresh_expires_at: '2099-01-08T00:00:00Z',
      })
    }
    if (url === '/api/me' && method === 'PATCH') {
      const patch = JSON.parse(String(init?.body))
      profile = { ...profile, handle: patch.handle, bio: patch.bio }
      return Response.json({
        id: 1,
        handle: profile.handle,
        bio: profile.bio,
        avatar_url: profile.avatar_url,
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
      <MemoryRouter initialEntries={['/u/alice']}>
        <Routes>
          <Route path="/u/:handle" element={<Profile />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )

  await screen.findByText('initial bio')
  fireEvent.click(screen.getByRole('button', { name: '编辑资料' }))

  // 上传头像
  const file = new File(['png'], 'me.png', { type: 'image/png' })
  fireEvent.change(screen.getByLabelText('上传头像'), {
    target: { files: [file] },
  })
  const img = (await screen.findByAltText(
    '@alice 的头像',
  )) as HTMLImageElement
  expect(img.getAttribute('src')).toBe('/avatars/1/pic.png')

  // 移除头像
  fireEvent.click(screen.getByRole('button', { name: '移除头像' }))
  await waitFor(() =>
    expect(screen.queryByAltText('@alice 的头像')).toBeNull(),
  )

  // 修改密码并更新本地会话令牌
  fireEvent.change(screen.getByLabelText('当前密码'), {
    target: { value: 'old pass' },
  })
  fireEvent.change(screen.getByLabelText('新密码'), {
    target: { value: 'new pass' },
  })
  fireEvent.click(screen.getByRole('button', { name: '确认修改' }))
  await waitFor(() => expect(getSession()?.token).toBe('jwt-rotated'))

  // 修改用户名与简介并自动跳转到新主页
  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: 'alice_v2' },
  })
  fireEvent.change(screen.getByLabelText(/个人简介/), {
    target: { value: 'updated bio' },
  })
  fireEvent.click(screen.getByRole('button', { name: '保存' }))

  await screen.findByText('@alice_v2')
  await screen.findByText('updated bio')
  expect(getSession()?.handle).toBe('alice_v2')
})

test('profile switches across followers, following and my liked posts tabs', async () => {
  setSession({
    handle: 'alice',
    token: 'jwt-alice',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'ref-alice',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })

  const fetch = vi.fn(async (url: string) => {
    if (url === '/api/users/alice') {
      return Response.json({
        handle: 'alice',
        bio: 'hi',
        joined: '2026-12-01T00:00:00Z',
        followers: 1,
        following: 1,
        posts: 0,
        followed_by_me: false,
      })
    }
    if (url === '/api/users/alice/posts?cursor=') {
      return Response.json({ posts: [], next_cursor: null })
    }
    if (url === '/api/users/alice/followers?cursor=') {
      return Response.json({
        users: [
          {
            id: 2,
            handle: 'bob',
            bio: 'follower bio',
            followers: 3,
            followed_by_me: true,
          },
        ],
        next_cursor: null,
      })
    }
    if (url === '/api/users/alice/following?cursor=') {
      return Response.json({
        users: [
          {
            id: 3,
            handle: 'carol',
            bio: 'following bio',
            followers: 10,
            followed_by_me: true,
          },
        ],
        next_cursor: null,
      })
    }
    if (url === '/api/me/likes?cursor=') {
      return Response.json({
        posts: [
          {
            id: 9,
            handle: 'carol',
            body: 'a post alice liked',
            media: [],
            created_at: '2026-12-27T00:00:00Z',
            likes: 4,
            liked: true,
            comments: 0,
          },
        ],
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
      <MemoryRouter initialEntries={['/u/alice']}>
        <Routes>
          <Route path="/u/:handle" element={<Profile />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )

  await screen.findByText('暂无动态')

  fireEvent.click(screen.getByRole('tab', { name: '粉丝' }))
  await screen.findByText('@bob')
  await screen.findByText('follower bio')

  fireEvent.click(screen.getByRole('tab', { name: '关注' }))
  await screen.findByText('@carol')
  await screen.findByText('following bio')

  fireEvent.click(screen.getByRole('tab', { name: '赞过' }))
  await screen.findByText('a post alice liked')
})
