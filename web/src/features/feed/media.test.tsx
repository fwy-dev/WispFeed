import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setSession } from '../../lib/api'
import { fileProblem } from '../../lib/upload'
import { Composer } from './Composer'
import { PostMedia } from './PostMedia'
import { PostItem } from './PostItem'
import { recommendedKey, type Round } from './rank'
import { latestOptions, shortsOptions } from './posts'

const photo = new File(['jpeg'], 'beach.jpg', { type: 'image/jpeg' })
const clip = new File(['video'], 'wave.mp4', { type: 'video/mp4' })
const button = (name: string) =>
  screen.getByRole('button', { name }) as HTMLButtonElement
const send = vi.fn()
const revoke = vi.fn()
const requestId = expect.stringMatching(/^[0-9a-f]{32}$/)

// 逐个模拟上传响应和浏览器进度事件
class Transfer {
  open = vi.fn()
  setRequestHeader = vi.fn()
  upload = { onprogress: (_event: ProgressEvent) => {} }
  onload = () => {}
  onabort = () => {}
  onloadend = () => {}
  status = 0
  response: unknown
  send(form: FormData) {
    send(this, form.get('file'))
  }
  abort() {
    this.onabort()
    this.onloadend()
  }
  finish(status: number, response: unknown) {
    this.status = status
    this.response = response
    this.onload()
    this.onloadend()
  }
}

beforeEach(() => {
  vi.stubGlobal('XMLHttpRequest', Transfer)
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = () => 'blob:test'
      static revokeObjectURL = revoke
    },
  )
  setSession({
    token: 'abc',
    handle: 'alice',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'ref-1',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })
})
afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

function composer(client = new QueryClient()) {
  const fetch = vi
    .fn()
    .mockResolvedValue(Response.json({ id: 1 }, { status: 201 }))
  vi.stubGlobal('fetch', fetch)
  render(
    <MemoryRouter>
      <QueryClientProvider client={client}>
        <Composer />
      </QueryClientProvider>
    </MemoryRouter>,
  )
  const pick = (...files: File[]) =>
    fireEvent.change(screen.getByLabelText('选择图片和视频'), {
      target: { files },
    })
  const write = (value: string) =>
    fireEvent.change(screen.getByLabelText('发布新动态'), {
      target: { value },
    })
  return { pick, write, fetch }
}

async function transfer(n: number) {
  await waitFor(() => expect(send).toHaveBeenCalledTimes(n))
  return send.mock.calls[n - 1][0] as Transfer
}

test('empty posts stay disabled, text keeps the original payload and Unicode limit', async () => {
  const { pick, write, fetch } = composer()
  write('   ')
  expect(button('发布').disabled).toBe(true)
  pick(photo)
  expect(button('发布').disabled).toBe(false)
  fireEvent.click(button('移除 beach.jpg'))
  expect(button('发布').disabled).toBe(true)
  expect(revoke).toHaveBeenCalledOnce()
  write('🌊'.repeat(281))
  expect(button('发布').disabled).toBe(true)
  write('🌊'.repeat(280))
  fireEvent.click(button('发布'))
  await screen.findByText('去个人主页查看')
  expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
    body: '🌊'.repeat(280),
    client_request_id: requestId,
  })
  expect(send).not.toHaveBeenCalled()
})

test.each([photo, clip])(
  'publish $name without text and clear the preview',
  async (file) => {
    const { pick, fetch } = composer()
    pick(file)
    expect(send).not.toHaveBeenCalled()
    fireEvent.click(button('发布'))
    const xhr = await transfer(1)
    expect(xhr.open).toHaveBeenCalledWith('POST', '/api/media/upload')
    expect(xhr.setRequestHeader).toHaveBeenCalledWith(
      'Authorization',
      'Bearer abc',
    )
    expect(send.mock.calls[0][1].name).toBe(file.name)
    act(() => xhr.finish(201, { media_id: 12, status: 'ready' }))
    await screen.findByText('去个人主页查看')
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      body: '',
      media_ids: [12],
      client_request_id: requestId,
    })
    expect(revoke).toHaveBeenCalledOnce()
    expect(button('发布').disabled).toBe(true)
  },
)

test.each([
  { name: '图片', files: [photo], refreshVideo: false },
  { name: '图片和视频', files: [photo, clip], refreshVideo: true },
])(
  '发布$name 后立即返回，只重新请求受影响列表的第一页',
  async ({ files, refreshVideo }) => {
    const client = new QueryClient({
      defaultOptions: { queries: { staleTime: 60_000 } },
    })
    const cached = {
      pages: [
        { posts: [], next_cursor: 8 },
        { posts: [], next_cursor: null },
      ],
      pageParams: [0, 8],
    }
    client.setQueryData(latestOptions.queryKey, cached)
    client.setQueryData(shortsOptions.queryKey, cached)
    const { pick, fetch } = composer(client)
    pick(...files)
    fireEvent.click(button('发布'))
    for (let i = 1; i <= files.length; i++) {
      const xhr = await transfer(i)
      act(() => xhr.finish(201, { media_id: i, status: 'ready' }))
    }
    await screen.findByText('去个人主页查看')
    expect(fetch).toHaveBeenCalledOnce()
    fetch
      .mockClear()
      .mockImplementation(async () =>
        Response.json({ posts: [{ id: 12 }], next_cursor: 12 }),
      )
    await client.fetchInfiniteQuery(latestOptions)
    await client.fetchInfiniteQuery(shortsOptions)
    const expected = ['/api/explore?cursor=']
    if (refreshVideo) expected.push('/api/explore/videos?cursor=')
    expect(fetch.mock.calls.map(([url]) => url)).toEqual(expected)
  },
)

test('reorder media, keep completed uploads through failures and retry only missing files', async () => {
  const { pick, write, fetch } = composer()
  write('海边')
  pick(photo, clip)
  fireEvent.click(button('上移 wave.mp4'))
  fireEvent.click(button('发布'))
  const first = await transfer(1)
  expect(send.mock.calls[0][1].name).toBe(clip.name)
  act(() => first.finish(201, { media_id: 18, status: 'ready' }))
  const second = await transfer(2)
  expect(send.mock.calls[1][1].name).toBe(photo.name)
  act(() => second.finish(503, { error: 'media storage unavailable' }))
  expect((await screen.findByRole('alert')).textContent).toContain(
    'beach.jpg 上传失败，媒体服务暂时不可用，请稍后重试。',
  )
  expect(fetch).not.toHaveBeenCalled()
  fireEvent.click(button('发布'))
  const retry = await transfer(3)
  expect(send.mock.calls[2][1].name).toBe(photo.name)
  fetch.mockResolvedValueOnce(
    Response.json({ error: 'try again' }, { status: 500 }),
  )
  act(() => retry.finish(201, { media_id: 24, status: 'ready' }))
  await screen.findByText('服务暂时不可用，请稍后重试。')
  fireEvent.click(button('发布'))
  await screen.findByText('去个人主页查看')
  expect(send).toHaveBeenCalledTimes(3)
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
    body: '海边',
    media_ids: [18, 24],
    client_request_id: requestId,
  })
  expect(fetch.mock.calls[1][1].body).toBe(fetch.mock.calls[0][1].body)
})

test('丢失发布响应时用同一编号重试，成功后同文新帖换编号', async () => {
  const { write, fetch } = composer()
  fetch
    .mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(Response.json({ id: 71 }, { status: 200 }))
    .mockResolvedValueOnce(Response.json({ id: 72 }, { status: 201 }))
  write('招新开始了')
  fireEvent.click(button('发布'))
  await screen.findByText(/未能确认发布结果/)
  fireEvent.click(button('发布'))
  await screen.findByText('去个人主页查看')
  expect(fetch.mock.calls[0][1].body).toBe(fetch.mock.calls[1][1].body)
  write('招新开始了')
  fireEvent.click(button('发布'))
  await screen.findByText('去个人主页查看')
  const ids = fetch.mock.calls.map(
    ([, opts]) => JSON.parse(opts.body).client_request_id,
  )
  expect(ids).toEqual([requestId, requestId, requestId])
  expect(ids[2]).not.toBe(ids[1])
})

test('编辑正文和重排附件分别换新编号，未变动的文件无需重传', async () => {
  const { pick, write, fetch } = composer()
  fetch
    .mockRejectedValueOnce(new TypeError('lost'))
    .mockResolvedValueOnce(
      Response.json(
        { error: 'post request id reused' },
        { status: 409 },
      ),
    )
    .mockResolvedValueOnce(Response.json({ id: 11 }, { status: 201 }))
  pick(photo, clip)
  fireEvent.click(button('发布'))
  const a = await transfer(1)
  act(() => a.finish(201, { media_id: 4, status: 'ready' }))
  const b = await transfer(2)
  act(() => b.finish(201, { media_id: 9, status: 'ready' }))
  await screen.findByRole('alert')
  write('新正文')
  fireEvent.click(button('发布'))
  await screen.findByText(/这次发布的内容与上次不同/)
  fireEvent.click(button('上移 wave.mp4'))
  fireEvent.click(button('发布'))
  await screen.findByText('去个人主页查看')
  const payloads = fetch.mock.calls.map(([, opts]) =>
    JSON.parse(opts.body),
  )
  expect(payloads.map((p) => p.media_ids)).toEqual([
    [4, 9],
    [4, 9],
    [9, 4],
  ])
  const ids = payloads.map((p) => p.client_request_id)
  expect(ids).toEqual([requestId, requestId, requestId])
  expect(new Set(ids).size).toBe(3)
  expect(send).toHaveBeenCalledTimes(2)
})

test('progress and cancel preserve the draft without publishing', async () => {
  const { pick, fetch } = composer()
  pick(clip)
  fireEvent.click(button('发布'))
  const xhr = await transfer(1)
  act(() =>
    xhr.upload.onprogress(
      new ProgressEvent('progress', {
        loaded: 4,
        total: 10,
        lengthComputable: true,
      }),
    ),
  )
  expect(screen.getByRole('progressbar').getAttribute('value')).toBe(
    '40',
  )
  expect(button('发布中…').disabled).toBe(true)
  fireEvent.click(button('取消'))
  await screen.findByRole('alert')
  expect(button('发布').disabled).toBe(false)
  expect(screen.getByText(clip.name)).toBeTruthy()
  expect(fetch).not.toHaveBeenCalled()
})

test('bad formats and empty or oversized files never start uploads', () => {
  const { pick } = composer()
  pick(new File(['a'], 'x.svg', { type: 'image/svg+xml' }))
  expect(screen.getByRole('alert').textContent).toContain('MP4')
  expect(button('发布').disabled).toBe(true)
  expect(
    fileProblem(new File([], 'empty.jpg', { type: 'image/jpeg' })),
  ).toMatch(/为空/)
  for (const [file, limit] of [
    [photo, 10],
    [clip, 100],
  ] as const) {
    const size = limit * 1024 * 1024
    const sample = new File([], file.name, { type: file.type })
    Object.defineProperty(sample, 'size', {
      value: size,
      configurable: true,
    })
    expect(fileProblem(sample)).toBeUndefined()
    Object.defineProperty(sample, 'size', { value: size + 1 })
    pick(sample)
    expect(screen.getByRole('alert').textContent).toContain(
      `${limit} MiB`,
    )
  }
  expect(send).not.toHaveBeenCalled()
})

test('the gallery uses the cover and switches away from a playing video', () => {
  const media = [
    {
      media_id: 1,
      position: 0,
      media_type: 'video',
      url: '/media/1/playback',
      cover_url: '/media/1/cover',
      size_bytes: 123,
    },
    {
      media_id: 2,
      position: 1,
      media_type: 'image',
      url: '/media/2',
      size_bytes: 87,
    },
  ] as const
  const { container } = render(
    <PostMedia handle="alice" media={[...media]} />,
  )
  const video = container.querySelector('video')!
  expect(video.controls).toBe(true)
  expect(video.getAttribute('poster')).toBe('/media/1/cover')
  expect(video.getAttribute('src')).toBe('/media/1/playback')
  expect(video.preload).toBe('none')
  fireEvent.click(button('查看附件 2（图片）'))
  expect(container.querySelector('video')).toBeNull()
  const img = screen.getByAltText('@alice 的图片，第 2 个附件，共 2 个')
  expect(img.getAttribute('src')).toBe('/media/2')
  fireEvent.error(img)
  expect(screen.getByText('下载文件').getAttribute('href')).toBe(
    '/media/2',
  )
})

test('videos without covers use original URLs and native controls', () => {
  const { container } = render(
    <PostMedia
      handle="alice"
      media={[
        {
          media_id: 1,
          media_type: 'video',
          url: '/media/1',
          size_bytes: 123,
          position: 0,
        },
      ]}
    />,
  )
  const video = container.querySelector('video')!
  expect(video.hasAttribute('poster')).toBe(false)
  expect(video.getAttribute('src')).toBe('/media/1')
  expect(video.preload).toBe('metadata')
})

test('removing a completed upload after a partial failure discards that draft only', async () => {
  const { pick, fetch } = composer()
  pick(photo, clip)
  fireEvent.click(button('发布'))
  const first = await transfer(1)
  act(() => first.finish(201, { media_id: 23, status: 'ready' }))
  const second = await transfer(2)
  act(() => second.finish(503, { error: 'unavailable' }))
  await screen.findByRole('alert')
  fireEvent.click(button('移除 beach.jpg'))
  expect(fetch).toHaveBeenCalledWith(
    '/api/media/23',
    expect.objectContaining({ method: 'DELETE' }),
  )
  fireEvent.click(button('移除 wave.mp4'))
  expect(fetch).toHaveBeenCalledOnce()
})

test('only the author can confirm deletion and refresh related lists', async () => {
  const client = new QueryClient()
  const invalidate = vi.spyOn(client, 'invalidateQueries')
  const fetch = vi
    .fn()
    .mockResolvedValue(new Response(null, { status: 204 }))
  const confirm = vi
    .fn()
    .mockReturnValueOnce(false)
    .mockReturnValueOnce(true)
  vi.stubGlobal('confirm', confirm)
  vi.stubGlobal('fetch', fetch)
  const post = {
    id: 34,
    body: 'hello',
    created_at: new Date().toISOString(),
    likes: 0,
    liked: false,
    media: [],
  }
  const remaining = { ...post, id: 35, handle: 'bob' }
  const round: Round = {
    pages: [
      {
        posts: [{ ...post, handle: 'alice' }, remaining],
        next_cursor: 19,
      },
    ],
    seen: [],
    quota: 2,
    newest: 34,
  }
  client.setQueryData(recommendedKey, round)
  client.setQueryData(latestOptions.queryKey, {
    pages: round.pages,
    pageParams: [0],
  })
  render(
    <MemoryRouter>
      <QueryClientProvider client={client}>
        <PostItem post={{ ...post, handle: 'alice' }} />
        <PostItem post={{ ...post, id: 35, handle: 'bob' }} />
      </QueryClientProvider>
    </MemoryRouter>,
  )
  fireEvent.click(button('删除动态'))
  expect(fetch).not.toHaveBeenCalled()
  fireEvent.click(button('删除动态'))
  await waitFor(() =>
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: ['notifications'],
    }),
  )
  expect(fetch).toHaveBeenCalledWith(
    '/api/posts/34',
    expect.objectContaining({ method: 'DELETE' }),
  )
  // 普通列表重查，推荐快照就地删帖，其他帖子和翻页游标不变。
  expect(
    client.getQueryState(latestOptions.queryKey)?.isInvalidated,
  ).toBe(true)
  expect(client.getQueryState(recommendedKey)?.isInvalidated).toBe(
    false,
  )
  expect(client.getQueryData<Round>(recommendedKey)?.pages).toEqual([
    { posts: [remaining], next_cursor: 19 },
  ])
  expect(invalidate).toHaveBeenCalledWith({
    queryKey: ['user', 'alice'],
  })
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ['unread'] })
})
