import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import { clearSession, getSession, setSession } from '../../lib/api'
import { PostItem } from '../feed/PostItem'
import { Welcome } from './Welcome'

afterEach(() => {
  cleanup()
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

function show(initial = '/welcome') {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter initialEntries={[initial]}>
        <Routes>
          <Route path="/welcome" element={<Welcome />} />
          <Route path="/admin" element={<p>管理后台入口</p>} />
          <Route path="/" element={<p>首页</p>} />
          <Route path="/u/:handle" element={<p>个人主页</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

test.each(['/login', '/users'])(
  'username and password via %s',
  async (path) => {
    const session = {
      handle: 'alice',
      token: 'jwt',
      expires_at: '2099-01-01T00:00:00Z',
      refresh_token: 'refresh-jwt',
      refresh_expires_at: '2099-01-08T00:00:00Z',
    }
    const fetch = vi
      .fn()
      .mockResolvedValue(Response.json({ ...session, id: 1 }))
    vi.stubGlobal('fetch', fetch)
    show('/welcome?next=%2Fu%2Falice')
    expect(screen.getByText('WispFeed')).toBeTruthy()
    if (path === '/users') fireEvent.click(screen.getByText('注册'))
    fireEvent.change(screen.getByLabelText('用户名'), {
      target: { value: 'alice' },
    })
    fireEvent.change(screen.getByLabelText('密码'), {
      target: { value: ' hello ' },
    })
    fireEvent.click(
      screen.getByText(path === '/users' ? '注册' : '登录'),
    )
    await screen.findByText('个人主页')
    expect(fetch.mock.calls[0][0]).toBe('/api' + path)
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      handle: 'alice',
      password: ' hello ',
    })
    expect(getSession()).toEqual(session)
  },
)

test('rejected login stays on the form', async () => {
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockResolvedValue(
        Response.json(
          { error: 'invalid username or password' },
          { status: 401 },
        ),
      ),
  )
  show()
  fireEvent.change(screen.getByLabelText('用户名'), {
    target: { value: 'alice' },
  })
  fireEvent.change(screen.getByLabelText('密码'), {
    target: { value: 'wrong' },
  })
  fireEvent.click(screen.getByText('登录'))
  await waitFor(() =>
    expect(screen.getByRole('alert').textContent).toContain(
      '用户名或密码错误。',
    ),
  )
  expect(getSession()).toBeNull()
})

test('guest can continue browsing or is sent to sign in on like', async () => {
  show('/welcome')
  fireEvent.click(screen.getByText('先随便看看'))
  await screen.findByText('首页')
  cleanup()

  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter initialEntries={['/explore']}>
        <Routes>
          <Route
            path="/explore"
            element={
              <PostItem
                post={{
                  id: 7,
                  handle: 'alice',
                  body: 'public note',
                  media: [],
                  created_at: new Date().toISOString(),
                  likes: 2,
                  liked: false,
                }}
              />
            }
          />
          <Route path="/welcome" element={<Welcome />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  fireEvent.click(screen.getByRole('button', { name: /点赞/ }))
  await screen.findByText('登录账号')

  // 跨标签页登录态写入后欢迎页自动跳回目标页面
  act(() => {
    setSession({
      handle: 'bob',
      token: 'jwt-2',
      expires_at: '2099-01-01T00:00:00Z',
      refresh_token: 'ref-2',
      refresh_expires_at: '2099-01-08T00:00:00Z',
    })
  })
  await screen.findByText('public note')
})

test('welcome redirects admin target to admin login page', async () => {
  show('/welcome?next=%2Fadmin')
  await screen.findByText('管理后台入口')
  expect(screen.queryByText('登录账号')).toBeNull()
})
