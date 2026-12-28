import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { clearSession, setSession, type Post } from '../../lib/api'
import { Home } from './Home'
import { PostItem } from './PostItem'
import { record, historySnapshot, clearReadHistory } from './history'

function post(id: number, video = false): Post {
  return {
    id,
    handle: 'other',
    body: '动态' + id,
    created_at: '2026-10-06T00:00:00Z',
    likes: 0,
    liked: false,
    media: video
      ? [
          {
            media_id: id,
            position: 0,
            size_bytes: 10,
            media_type: 'video',
            url: '/media/' + id,
            cover_url: '/cover/' + id,
          },
        ]
      : [],
  }
}
let visible: (height: number) => void
beforeEach(() => {
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(cb: IntersectionObserverCallback) {
        visible = (height: number) =>
          cb(
            [
              {
                isIntersecting: height > 0,
                intersectionRect: { height },
                boundingClientRect: { height: 200 },
              } as IntersectionObserverEntry,
            ],
            this as unknown as IntersectionObserver,
          )
      }
      observe() {}
      disconnect() {}
    },
  )
  vi.stubGlobal('scrollTo', vi.fn())
})
afterEach(() => {
  cleanup()
  clearSession()
  clearReadHistory()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
function mount(component = <Home />) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>{component}</MemoryRouter>
    </QueryClientProvider>,
  )
}
function respond(posts: Post[]) {
  return Response.json({ posts, next_cursor: null })
}
const button = (name: string) => screen.getByRole('button', { name })

test('当前轮看过的帖子不影响下一页，主动刷新才过滤并支持回看，失败时保留原列表', async () => {
  const posts = [7, 6, 5, 4, 3, 2, 1].map((id) => post(id))
  let fail = false
  const fetch = vi.fn(async (url: string) => {
    if (url.includes('/hot'))
      return Response.json({ source: 'fallback', posts: [post(99)] })
    return fail ? new Response(null, { status: 503 }) : respond(posts)
  })
  vi.stubGlobal('fetch', fetch)
  mount()
  await screen.findByText('动态7')
  expect(screen.getAllByRole('article')).toHaveLength(5)
  record(posts[0], 'read')
  fireEvent.click(button('加载更多'))
  expect(screen.getAllByRole('article')).toHaveLength(7)
  expect(screen.getByText('动态7')).toBeTruthy()
  expect(fetch).toHaveBeenCalledTimes(2)
  fail = true
  fireEvent.click(button('换一批'))
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(4))
  await screen.findByText('换一批')
  expect(screen.getAllByRole('article')).toHaveLength(7)
  fail = false
  fireEvent.click(button('换一批'))
  await waitFor(() => expect(screen.queryByText('动态7')).toBeNull())
  expect(screen.queryByText('动态99')).toBeNull()
  fireEvent.click(button('回看已读'))
  expect(screen.getByText('动态7')).toBeTruthy()
  expect(screen.getAllByRole('article')).toHaveLength(1)
  fireEvent.click(button('返回推荐'))
  expect(screen.getByText('动态6')).toBeTruthy()
})
test('发布后重新读取推荐首屏，已读过滤不影响关注列表', async () => {
  setSession({
    handle: 'alice',
    token: 'abc',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'r',
    refresh_expires_at: '2099-01-02T00:00:00Z',
  })
  const posts = [post(1)]
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (url === '/api/posts') {
        posts.unshift(post(2))
        return Response.json({ id: 2 }, { status: 201 })
      }
      if (url === '/api/me/seen')
        return Response.json({ post_ids: [1] })
      if (url.includes('/hot'))
        return Response.json({ source: 'window', posts: [] })
      return respond(posts)
    }),
  )
  mount()
  await screen.findByText('最近的动态都看过了')
  fireEvent.change(screen.getByLabelText('发布新动态'), {
    target: { value: '新的内容' },
  })
  fireEvent.click(button('发布'))
  await screen.findByText('动态2')
  expect(screen.queryByText('动态1')).toBeNull()
  fireEvent.click(screen.getByRole('tab', { name: '关注' }))
  await screen.findByText('动态1')
})
test('图文低于半屏和后台不计时，足够可见时区分曝光、已读与深度阅读', () => {
  vi.useFakeTimers()
  mount(<PostItem post={post(1)} />)
  visible(90)
  vi.advanceTimersByTime(3000)
  expect(historySnapshot()).toHaveLength(0)
  visible(170)
  vi.advanceTimersByTime(1000)
  expect(historySnapshot()[0].exposed).toBe(true)
  const hidden = vi
    .spyOn(document, 'hidden', 'get')
    .mockReturnValue(true)
  vi.advanceTimersByTime(4000)
  expect(historySnapshot()[0].read).toBeUndefined()
  hidden.mockReturnValue(false)
  vi.advanceTimersByTime(2000)
  expect(historySnapshot()[0].read).toBe(true)
  expect(historySnapshot()[0].deep).toBeUndefined()
  vi.advanceTimersByTime(3000)
  expect(historySnapshot()[0].deep).toBe(true)
})
test('先播放点击的视频，预加载和拖动不计入已看，退出后保留原卡片', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => respond([post(9, true), post(3, true)])),
  )
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue()
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(
    () => {},
  )
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open')
  }
  mount(<PostItem post={post(3, true)} />)
  const card = screen.getByRole('article')
  fireEvent.click(screen.getByRole('button', { name: /播放 @other/ }))
  const dialog = await screen.findByRole('dialog')
  await within(dialog).findByText('1 / 2')
  const [video, neighbor] = within(dialog).getAllByTestId(
    'short-video',
  ) as HTMLVideoElement[]
  expect(video.getAttribute('data-post-id')).toBe('3')
  expect(neighbor.getAttribute('data-post-id')).toBe('9')
  for (const v of [video, neighbor]) {
    Object.defineProperty(v, 'paused', {
      value: false,
      configurable: true,
    })
    Object.defineProperty(v, 'duration', {
      value: 10,
      configurable: true,
    })
    fireEvent.playing(v)
  }
  fireEvent.seeking(video)
  video.currentTime = 7
  fireEvent.seeked(video)
  expect(historySnapshot()).toHaveLength(0)
  vi.useFakeTimers()
  fireEvent.playing(video)
  act(() => {
    vi.advanceTimersByTime(2200)
  })
  video.currentTime = 9.2
  neighbor.currentTime = 2.2
  fireEvent.timeUpdate(video)
  fireEvent.timeUpdate(neighbor)
  expect(historySnapshot().map((r) => r.id)).toEqual([3])
  expect(historySnapshot()[0].watched).toBe(true)
  expect(historySnapshot()[0].deep).toBeUndefined()
  fireEvent.click(button('返回动态'))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByRole('article')).toBe(card)
  expect(document.documentElement.style.overflow).toBe('')
})
