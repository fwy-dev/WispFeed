import {
  ApiError,
  assertAccount,
  ensureFreshToken,
  getSession,
  refreshSession,
  rejectSession,
  request,
} from './api'
import { apiMessage, DisplayError } from './messages'

export const accept = 'image/jpeg,image/png,image/gif,video/mp4'
export const CHUNK_SIZE = 5 * 1024 * 1024

export function fileProblem(file: File) {
  if (!accept.split(',').includes(file.type))
    return '请选择 JPEG、PNG、GIF 图片或 MP4 视频。'
  if (!file.size) return '文件为空，请重新选择。'
  const video = file.type === 'video/mp4'
  const limit = video ? 100 : 10
  if (file.size > limit * 1024 * 1024)
    return `${video ? '视频' : '图片'}不能超过 ${limit} MiB。`
}

type ChunkSession = {
  upload_id: string
  chunk_size: number
  total_chunks: number
  uploaded_parts: number[]
  resumed?: boolean
}

type UploadResult = {
  media_id: number
  status: string
}

export async function sha256Hex(blob: Blob): Promise<string> {
  const buf = await blob.arrayBuffer()
  const digest = await crypto.subtle.digest('SHA-256', buf)
  return Array.from(new Uint8Array(digest), (b) =>
    b.toString(16).padStart(2, '0'),
  ).join('')
}

function partByteSize(
  fileSize: number,
  chunkSize: number,
  totalChunks: number,
  part: number,
) {
  if (part < totalChunks) return chunkSize
  return fileSize - (totalChunks - 1) * chunkSize
}

// 大文件分片上传：计算整文件与逐片 SHA-256，支持按 file_sha256 自动断点续传并跳过已传分片。
export async function uploadChunked(
  file: File,
  signal: AbortSignal,
  progress: (percent: number) => void,
  chunkSize = CHUNK_SIZE,
): Promise<number> {
  signal.throwIfAborted()
  const owner = getSession()
  const fileHash = await sha256Hex(file)
  signal.throwIfAborted()
  assertAccount(owner)

  const session = await request<ChunkSession>('/uploads/init', {
    method: 'POST',
    signal,
    json: {
      filename: file.name,
      content_type: file.type,
      file_size: file.size,
      chunk_size: chunkSize,
      file_sha256: fileHash,
    },
  })

  const effectiveChunkSize = session.chunk_size
  const done = new Set(session.uploaded_parts)
  let uploadedBytes = 0
  for (const part of done) {
    if (part >= 1 && part <= session.total_chunks) {
      uploadedBytes += partByteSize(
        file.size,
        effectiveChunkSize,
        session.total_chunks,
        part,
      )
    }
  }
  if (uploadedBytes > 0) {
    progress(
      Math.min(99, Math.floor((uploadedBytes * 100) / file.size)),
    )
  }

  for (let part = 1; part <= session.total_chunks; part++) {
    if (done.has(part)) continue
    signal.throwIfAborted()
    const start = (part - 1) * effectiveChunkSize
    const end = Math.min(start + effectiveChunkSize, file.size)
    const slice = file.slice(start, end)
    const partHash = await sha256Hex(slice)
    signal.throwIfAborted()
    assertAccount(owner)

    await request(`/uploads/${session.upload_id}/parts/${part}`, {
      method: 'PUT',
      signal,
      headers: { 'X-Chunk-SHA256': partHash },
      body: slice,
    })
    uploadedBytes += end - start
    progress(
      Math.min(99, Math.floor((uploadedBytes * 100) / file.size)),
    )
  }

  signal.throwIfAborted()
  assertAccount(owner)
  const result = await request<UploadResult>(
    `/uploads/${session.upload_id}/complete`,
    { method: 'POST', signal },
  )
  assertAccount(owner)
  if (
    result?.status !== 'ready' ||
    !Number.isSafeInteger(result.media_id) ||
    result.media_id <= 0
  ) {
    throw new DisplayError('上传失败，请重试。')
  }
  progress(100)
  return result.media_id
}

function sendUpload(
  file: File,
  token: string | null,
  signal: AbortSignal,
  progress: (percent: number) => void,
) {
  return new Promise<number>((resolve, reject) => {
    signal.throwIfAborted()
    const xhr = new XMLHttpRequest()
    xhr.open('POST', '/api/media/upload')
    if (token) xhr.setRequestHeader('Authorization', `Bearer ${token}`)
    xhr.responseType = 'json'
    xhr.timeout = 320_000
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && e.total)
        progress(Math.floor((e.loaded * 100) / e.total))
    }
    xhr.onload = () => {
      const result = xhr.response
      if (
        xhr.status === 201 &&
        result?.status === 'ready' &&
        Number.isSafeInteger(result.media_id) &&
        result.media_id > 0
      ) {
        resolve(result.media_id)
      } else {
        reject(
          new ApiError(
            xhr.status,
            apiMessage(xhr.status, result?.error),
          ),
        )
      }
    }
    xhr.onerror = xhr.ontimeout = () =>
      reject(new DisplayError('上传中断，请重试。'))
    const cancel = () => xhr.abort()
    xhr.onabort = () => reject(signal.reason)
    xhr.onloadend = () => signal.removeEventListener('abort', cancel)
    signal.addEventListener('abort', cancel)
    const form = new FormData()
    form.append('file', file)
    xhr.send(form)
  })
}

// 分片需要 Web Crypto。浏览器不支持时直接上传整文件，避免会话创建后切换协议。
export async function upload(
  file: File,
  signal: AbortSignal,
  progress: (percent: number) => void,
): Promise<number> {
  signal.throwIfAborted()
  if (
    file.size > CHUNK_SIZE &&
    typeof globalThis.crypto?.subtle?.digest === 'function'
  ) {
    return uploadChunked(file, signal, progress)
  }
  const owner = getSession()
  const token = await ensureFreshToken()
  assertAccount(owner)
  let mediaID: number
  try {
    mediaID = await sendUpload(file, token, signal, progress)
  } catch (error) {
    if (
      !(error instanceof ApiError) ||
      error.status !== 401 ||
      !token
    ) {
      throw error
    }
    assertAccount(owner)
    const next = await refreshSession(token)
    assertAccount(owner)
    if (!next?.token) {
      rejectSession(token)
      throw error
    }
    mediaID = await sendUpload(file, next.token, signal, progress)
  }
  assertAccount(owner)
  return mediaID
}
