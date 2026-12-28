import {
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { clearSession, type Page, type Post } from '../../lib/api'
import { Shorts } from './Shorts'

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function makeVideoPost(id: number): Post {
  return {
    id,
    handle: `creator${id}`,
    body: `Short clip #${id}`,
    media: [
      {
        media_id: id * 10,
        media_type: 'video',
        position: 0,
        size_bytes: 1024,
        url: `/media/${id * 10}/playback`,
        cover_url: `/media/${id * 10}/cover`,
      },
    ],
    created_at: new Date().toISOString(),
    likes: id,
    liked: false,
    comments: 1,
  }
}

beforeEach(() => {
  localStorage.clear()
  clearSession()
})

afterEach(() => {
  cleanup()
  focusManager.setFocused(undefined)
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('mounts only active ± 1 video players while keeping equal-height slots and prefetches next page', async () => {
  const playSpy = vi
    .spyOn(HTMLMediaElement.prototype, 'play')
    .mockImplementation(() => Promise.resolve())
  const pauseSpy = vi
    .spyOn(HTMLMediaElement.prototype, 'pause')
    .mockImplementation(() => {})

  const page1: Page = {
    posts: [5, 4, 3, 2, 1].map(makeVideoPost),
    next_cursor: 1,
  }
  const page2: Page = {
    posts: [101, 100].map(makeVideoPost),
    next_cursor: null,
  }

  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input)
    if (url === '/api/explore/videos?cursor=')
      return jsonResponse(page1)
    if (url === '/api/explore/videos?cursor=1')
      return jsonResponse(page2)
    if (url.includes('/comments')) {
      return jsonResponse({ comments: [], next_cursor: null })
    }
    throw new Error(`unexpected fetch: ${url}`)
  })
  vi.stubGlobal('fetch', fetchMock)

  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })

  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={['/shorts']}>
        <Routes>
          <Route path="/shorts" element={<Shorts />} />
          <Route path="/welcome" element={<div>Welcome Page</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )

  // 全部 5 个等高槽位都在 DOM 中，但仅 index 0 和 1 挂载 <video>
  await screen.findByText('1 / 5')
  expect(document.querySelectorAll('[data-short-index]').length).toBe(5)
  const initialVideos = screen.getAllByTestId('short-video')
  expect(
    initialVideos.map((v) => v.getAttribute('data-post-id')),
  ).toEqual(['5', '4'])
  expect(initialVideos[0].getAttribute('preload')).toBe('auto')
  expect(initialVideos[1].getAttribute('preload')).toBe('metadata')
  expect(screen.getAllByTestId('short-placeholder').length).toBe(3)
  expect(playSpy).toHaveBeenCalled()

  // 向下切换两格到 index 2（帖子 #3）：仅挂载 index 1, 2, 3（帖子 4, 3, 2），index 0 卸载
  const nextButtons = screen.getAllByRole('button', {
    name: '下一个视频',
  })
  fireEvent.click(nextButtons[0])
  await screen.findByText('2 / 5')
  fireEvent.click(
    screen.getAllByRole('button', { name: '下一个视频' })[1],
  )
  await screen.findByText('3 / 5')

  const midVideos = screen.getAllByTestId('short-video')
  expect(midVideos.map((v) => v.getAttribute('data-post-id'))).toEqual([
    '4',
    '3',
    '2',
  ])
  expect(pauseSpy).toHaveBeenCalled()

  // 再切到 index 3（距离末尾 <= 2），触发自动预拉下一页
  fireEvent.click(
    screen.getAllByRole('button', { name: '下一个视频' })[2],
  )
  await waitFor(() => {
    expect(screen.getByText('4 / 7')).toBeTruthy()
  })
  expect(document.querySelectorAll('[data-short-index]').length).toBe(7)
  expect(
    fetchMock.mock.calls.some(
      (call) => String(call[0]) === '/api/explore/videos?cursor=1',
    ),
  ).toBe(true)

  // 静音按钮切换、评论抽屉打开与关闭
  const muteBtn = screen.getByRole('button', { name: '取消静音' })
  fireEvent.click(muteBtn)
  expect(screen.getByRole('button', { name: '静音' })).toBeTruthy()

  fireEvent.click(
    screen.getAllByRole('button', { name: '评论，共 1 条' })[3],
  )
  await screen.findByRole('dialog', { name: '视频评论' })
  fireEvent.click(screen.getByRole('button', { name: '关闭评论' }))
  expect(screen.queryByRole('dialog', { name: '视频评论' })).toBeNull()

  // 游客点赞跳转到登录页
  fireEvent.click(
    screen.getAllByRole('button', { name: /点赞，共 2 个赞/ })[0],
  )
  await screen.findByText('Welcome Page')
})

function watchShorts(fetchMock: typeof fetch) {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue()
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(
    () => {},
  )
  vi.stubGlobal('fetch', fetchMock)
  const client = new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 60_000,
        refetchOnWindowFocus: false,
        retry: false,
      },
    },
  })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Shorts />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

async function tick() {
  await act(() => vi.advanceTimersByTimeAsync(10_000))
}

const page = (...ids: number[]) =>
  jsonResponse({
    posts: ids.map(makeVideoPost),
    next_cursor: null,
  })

test('停留时只探测最新视频，检查失败、没有更新和发现新视频都不中断当前播放', async () => {
  const fetchMock = vi
    .fn<typeof fetch>()
    .mockResolvedValueOnce(page(5, 4, 3))
    .mockResolvedValueOnce(jsonResponse({}, 503))
    .mockResolvedValueOnce(page(5))
    .mockResolvedValueOnce(page(7))
    .mockResolvedValueOnce(page(7, 6, 5, 4, 3))
  const { unmount } = watchShorts(fetchMock)
  await screen.findByText('1 / 3')
  fireEvent.keyDown(window, { key: 'ArrowDown' })
  const current = screen.getByLabelText('@creator4 的短视频')
  fireEvent.click(current)
  expect(screen.getByLabelText('继续播放')).toBeTruthy()
  expect(fetchMock).toHaveBeenCalledTimes(1)

  await tick()
  await tick()
  expect(screen.queryByText('查看新视频')).toBeNull()
  await tick()
  const notice = await screen.findByRole('button', {
    name: '查看新视频',
  })
  expect(screen.getByText('2 / 3')).toBeTruthy()
  expect(screen.getByLabelText('@creator4 的短视频')).toBe(current)
  expect(screen.getByLabelText('继续播放')).toBeTruthy()
  expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
    '/api/explore/videos?cursor=',
    '/api/explore/videos?limit=1',
    '/api/explore/videos?limit=1',
    '/api/explore/videos?limit=1',
  ])

  fireEvent.click(notice)
  await screen.findByText('1 / 5')
  expect(
    document
      .querySelector('[data-active=true]')
      ?.getAttribute('data-post-id'),
  ).toBe('7')
  expect(screen.queryByLabelText('继续播放')).toBeNull()
  expect(screen.queryByText('查看新视频')).toBeNull()
  expect(fetchMock.mock.calls[4][0]).toBe('/api/explore/videos?cursor=')
  unmount()
  await tick()
  expect(fetchMock).toHaveBeenCalledTimes(5)
})

test('空列表自动出现第一条视频，切到后台停止检查，切回后只检查最新一条', async () => {
  const fetchMock = vi
    .fn<typeof fetch>()
    .mockResolvedValueOnce(page())
    .mockResolvedValueOnce(page(10))
    .mockResolvedValueOnce(page(11))
  watchShorts(fetchMock)
  await screen.findByText('暂无短视频')
  await tick()
  await screen.findByText('1 / 1')
  expect(screen.getByLabelText('@creator10 的短视频')).toBeTruthy()
  expect(screen.queryByText('查看新视频')).toBeNull()
  act(() => focusManager.setFocused(false))
  await tick()
  expect(fetchMock).toHaveBeenCalledTimes(2)
  act(() => focusManager.setFocused(true))
  await screen.findByText('查看新视频')
  expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
    '/api/explore/videos?cursor=',
    '/api/explore/videos?cursor=',
    '/api/explore/videos?limit=1',
  ])
})

test('只有当前视频有进度条，拖动与快进快退不换片，输入文字时忽略快捷键', async () => {
  watchShorts(vi.fn<typeof fetch>().mockResolvedValueOnce(page(5, 4)))
  await screen.findByText('1 / 2')
  const range = screen.getByRole('slider', {
    name: '视频进度',
  }) as HTMLInputElement
  const [el, other] = screen.getAllByTestId(
    'short-video',
  ) as HTMLVideoElement[]
  expect(range.disabled).toBe(true)
  Object.defineProperty(el, 'duration', { value: 30 })
  fireEvent.loadedMetadata(el)
  expect(range.disabled).toBe(false)
  fireEvent.change(range, { target: { value: '18.5' } })
  expect(el.currentTime).toBe(18.5)
  fireEvent.click(screen.getByLabelText('快进 5 秒'))
  expect(el.currentTime).toBe(23.5)
  fireEvent.keyDown(range, { key: 'ArrowRight' })
  fireEvent.keyDown(window, { key: 'ArrowRight' })
  expect(el.currentTime).toBe(30)
  fireEvent.keyDown(window, { key: 'ArrowLeft' })
  expect(el.currentTime).toBe(25)
  fireEvent.timeUpdate(el)
  expect(range.getAttribute('aria-valuetext')).toBe('0:25 / 0:30')
  const input = document.body.appendChild(
    document.createElement('textarea'),
  )
  fireEvent.keyDown(input, { key: 'ArrowLeft' })
  input.remove()
  expect(el.currentTime).toBe(25)
  fireEvent.change(range, { target: { value: '2' } })
  fireEvent.click(screen.getByLabelText('后退 5 秒'))
  expect(el.currentTime).toBe(0)
  expect(other.currentTime).toBe(0)
  expect(screen.getByText('1 / 2')).toBeTruthy()
})
