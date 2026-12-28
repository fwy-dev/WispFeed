import { sleep, rejectSession } from './api'

export type LiveEvent = { id: string; event: string; data: string }
export type Status = 'live' | 'away'
export type TokenSource =
  | string
  | ((refresh?: boolean) => Promise<string | null>)

// 按事件流格式解析文本，保留跨数据块的未完成事件
export function parser(onEvent: (e: LiveEvent) => void) {
  let rest = ''
  return (chunk: string) => {
    const blocks = (rest + chunk).split(/\r?\n\r?\n/)
    rest = blocks.pop() ?? ''
    for (const block of blocks) {
      const e = { id: '', event: 'message', data: '' }
      for (const line of block.split(/\r?\n/)) {
        // 冒号开头的心跳注释不参与事件解析
        const [, field, value] = /^(\w+): ?(.*)$/.exec(line) ?? []
        if (field === 'data') e.data += (e.data && '\n') + value
        if (field === 'id' || field === 'event') e[field] = value
      }
      if (e.data) onEvent(e)
    }
  }
}

// 通过 fetch 携带令牌并保持事件流；支持在 401 或令牌到期重连前自动刷新。
export async function listen(
  source: TokenSource,
  onEvent: (e: LiveEvent) => void,
  onStatus: (s: Status) => void,
  signal: AbortSignal,
) {
  let lastID = ''
  const parse = parser((e) => {
    if (e.id) lastID = e.id
    onEvent(e)
  })
  let wait = 1000
  let retried401 = false
  while (!signal.aborted) {
    const token =
      typeof source === 'string' ? source : await source(false)
    if (!token) {
      onStatus('away')
      return
    }
    const headers: Record<string, string> = {
      Authorization: `Bearer ${token}`,
    }
    if (lastID) headers['Last-Event-ID'] = lastID
    try {
      const res = await fetch('/api/live', { headers, signal })
      if (res.status === 401) {
        if (typeof source === 'string' || retried401) {
          rejectSession(token)
          onStatus('away')
          return
        }
        const next = await source(true)
        if (!next) {
          onStatus('away')
          return
        }
        retried401 = true
        continue
      }
      retried401 = false
      const after = Number(res.headers.get('Retry-After')) * 1000
      wait = Math.max(wait, after)
      if (res.ok && res.body) {
        onStatus('live')
        wait = 1000
        const text = res.body.pipeThrough(new TextDecoderStream())
        const reader = text.getReader()
        try {
          for (;;) {
            const { done, value } = await reader.read()
            if (done) break
            parse(value)
          }
        } finally {
          reader.releaseLock()
        }
      }
    } catch {
      if (signal.aborted) return
    }
    if (signal.aborted) return
    onStatus('away')
    await new Promise<void>((done) => {
      const doneOnce = () => {
        signal.removeEventListener('abort', doneOnce)
        done()
      }
      signal.addEventListener('abort', doneOnce)
      sleep(wait + Math.random() * 500).then(doneOnce)
    })
    wait = Math.min(wait * 2, 30_000)
  }
}
