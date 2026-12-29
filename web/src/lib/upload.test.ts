import { afterEach, expect, test, vi } from 'vitest'
import { clearSession, getSession, setSession } from './api'
import { CHUNK_SIZE, sha256Hex, upload, uploadChunked } from './upload'

afterEach(() => {
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

test('uploadChunked resumes existing parts, verifies per-chunk SHA-256 and completes', async () => {
  setSession({
    handle: 'alice',
    token: 'jwt-alice',
    expires_at: '2099-01-01T00:00:00Z',
    refresh_token: 'ref-alice',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })

  const payload = new Uint8Array(100)
  for (let i = 0; i < payload.length; i++) payload[i] = i
  const file = new File([payload], 'clip.mp4', { type: 'video/mp4' })
  const expectedFileHash = await sha256Hex(file)
  const expectedPart2Hash = await sha256Hex(file.slice(40, 80))
  const expectedPart3Hash = await sha256Hex(file.slice(80, 100))

  const uploadedParts: { part: number; hash: string | null }[] = []
  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/uploads/init') {
      const body = JSON.parse(String(init?.body))
      expect(body).toEqual({
        filename: 'clip.mp4',
        content_type: 'video/mp4',
        file_size: 100,
        chunk_size: 40,
        file_sha256: expectedFileHash,
      })
      // 模拟断点续传：第 1 片已上传，客户端应只补传第 2、3 片
      return Response.json({
        upload_id: 'u-123',
        chunk_size: 40,
        total_chunks: 3,
        uploaded_parts: [1],
        resumed: true,
      })
    }
    if (url.startsWith('/api/uploads/u-123/parts/')) {
      const part = Number(url.split('/').pop())
      const hash = new Headers(init?.headers).get('X-Chunk-SHA256')
      uploadedParts.push({ part, hash })
      return Response.json({ part_number: part, etag: `etag-${part}` })
    }
    if (url === '/api/uploads/u-123/complete') {
      return Response.json(
        { media_id: 77, status: 'ready' },
        { status: 201 },
      )
    }
    return new Response(null, { status: 404 })
  })
  vi.stubGlobal('fetch', fetch)

  const progressSteps: number[] = []
  const mediaID = await uploadChunked(
    file,
    new AbortController().signal,
    (p) => progressSteps.push(p),
    40,
  )

  expect(mediaID).toBe(77)
  expect(uploadedParts).toEqual([
    { part: 2, hash: expectedPart2Hash },
    { part: 3, hash: expectedPart3Hash },
  ])
  expect(progressSteps).toEqual([40, 80, 99, 100])
})

test('uploadChunked aborts cleanly without completing', async () => {
  const file = new File([new Uint8Array(80)], 'clip.mp4', {
    type: 'video/mp4',
  })
  const stop = new AbortController()
  const urls: string[] = []
  const fetch = vi.fn(async (url: string) => {
    urls.push(url)
    if (url === '/api/uploads/init') {
      return Response.json({
        upload_id: 'u-abort',
        chunk_size: 40,
        total_chunks: 2,
        uploaded_parts: [],
      })
    }
    stop.abort(new DOMException('Aborted', 'AbortError'))
    return Response.json({ part_number: 1, etag: 'e1' })
  })
  vi.stubGlobal('fetch', fetch)

  await expect(
    uploadChunked(file, stop.signal, vi.fn(), 40),
  ).rejects.toThrow()
  expect(urls).toEqual([
    '/api/uploads/init',
    '/api/uploads/u-abort/parts/1',
  ])
})

function login(handle: string) {
  setSession({
    handle,
    token: 'jwt-' + handle,
    refresh_token: 'ref-' + handle,
    expires_at: '2099-01-01T00:00:00Z',
    refresh_expires_at: '2099-01-08T00:00:00Z',
  })
}

test('a late XHR 401 never retries a file under a different account', async () => {
  login('alice')
  const sends: string[] = []
  class UploadXHR {
    upload = {}
    status = 401
    auth = ''
    onload = vi.fn()
    onloadend = vi.fn()
    open() {}
    setRequestHeader(_: string, value: string) {
      this.auth = value
    }
    send() {
      sends.push(this.auth)
      login('bob')
      this.onload()
      this.onloadend()
    }
  }
  vi.stubGlobal('XMLHttpRequest', UploadXHR)
  const file = new File(['a'], 'photo.jpg', { type: 'image/jpeg' })
  await expect(
    upload(file, new AbortController().signal, vi.fn()),
  ).rejects.toThrow('账号已切换')
  expect(sends).toEqual(['Bearer jwt-alice'])
  expect(getSession()?.handle).toBe('bob')
})

test('a switch between chunks stops the next part and completion', async () => {
  login('alice')
  const urls: string[] = []
  vi.stubGlobal('fetch', async (url: string) => {
    urls.push(url)
    if (url === '/api/uploads/init') {
      return Response.json({
        upload_id: 'u-alice',
        chunk_size: 40,
        total_chunks: 2,
        uploaded_parts: [],
      })
    }
    return Response.json({ part_number: 1 })
  })
  const file = new File([new Uint8Array(80)], 'clip.mp4', {
    type: 'video/mp4',
  })
  await expect(
    uploadChunked(
      file,
      new AbortController().signal,
      () => login('bob'),
      40,
    ),
  ).rejects.toThrow('账号已切换')
  expect(urls).toEqual([
    '/api/uploads/init',
    '/api/uploads/u-alice/parts/1',
  ])
})

test('浏览器缺少 Web Crypto 时，大文件只发一次整文件上传请求', async () => {
  login('alice')
  vi.stubGlobal('crypto', {})
  const fetch = vi.fn()
  vi.stubGlobal('fetch', fetch)
  const open = vi.fn()
  const send = vi.fn()
  class UploadXHR {
    upload = {}
    status = 201
    response = { media_id: 77, status: 'ready' }
    open = open
    onload = vi.fn()
    onloadend = vi.fn()
    setRequestHeader() {}
    send(form: FormData) {
      send(form.get('file'))
      this.onload()
      this.onloadend()
    }
  }
  vi.stubGlobal('XMLHttpRequest', UploadXHR)
  const file = new File([new Uint8Array(CHUNK_SIZE + 1)], 'clip.mp4', {
    type: 'video/mp4',
  })
  await expect(
    upload(file, new AbortController().signal, vi.fn()),
  ).resolves.toBe(77)
  expect(open).toHaveBeenCalledWith('POST', '/api/media/upload')
  expect(send).toHaveBeenCalledTimes(1)
  expect(send).toHaveBeenCalledWith(file)
  expect(fetch).not.toHaveBeenCalled()
})

test('浏览器支持 Web Crypto 时，大文件分片失败不会重复上传整文件', async () => {
  login('alice')
  const xhr = vi.fn()
  vi.stubGlobal('XMLHttpRequest', xhr)
  const fetch = vi.fn(async () => new Response(null, { status: 503 }))
  vi.stubGlobal('fetch', fetch)
  const file = new File([new Uint8Array(CHUNK_SIZE + 1)], 'clip.mp4', {
    type: 'video/mp4',
  })
  await expect(
    upload(file, new AbortController().signal, vi.fn()),
  ).rejects.toMatchObject({ status: 503 })
  expect(fetch).toHaveBeenCalledWith(
    '/api/uploads/init',
    expect.anything(),
  )
  expect(xhr).not.toHaveBeenCalled()
})
