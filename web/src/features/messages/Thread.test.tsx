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
import { clearSession, setSession } from '../../lib/api'
import { listen } from '../../lib/stream'
import { useLive } from '../live/useLive'
import { Inbox } from './Inbox'
import { Thread } from './Thread'

vi.mock('../../lib/stream', () => ({ listen: vi.fn() }))

function Live() {
  useLive()
  return null
}

afterEach(() => {
  cleanup()
  clearSession()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const peer = { id: 2, handle: 'bob' }
const msg = {
  id: 25,
  sender_id: 2,
  recipient_id: 1,
  body: '晚上有空吗',
  created_at: '2026-01-01T09:00:00Z',
}
const page = {
  peer,
  messages: [msg],
  next_cursor: null,
  can_send: true,
}
const restricted = {
  ...page,
  messages: [{ ...msg, sender_id: 1, recipient_id: 2 }],
  can_send: false,
  send_restriction: 'mutual_follow_required',
}
const hint =
  '你们还未互相关注，暂时只能发送一条消息。互相关注后即可继续聊天。'
function refreshPermission() {
  const [, event] = vi.mocked(listen).mock.calls.at(-1)!
  event({ id: '', event: 'dm_permission', data: '{"peer_id":2}' })
}
function open(path: string, fetchMock: typeof fetch) {
  setSession({
    handle: 'alice',
    token: 'jwt',
    refresh_token: 'ref',
    expires_at: '2099-01-01',
    refresh_expires_at: '2099-01-08',
  })
  vi.stubGlobal('fetch', fetchMock)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <Live />
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/messages" element={<Inbox />} />
          <Route path="/messages/:peer" element={<Thread />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

test('最近会话直达聊天，后台不清未读，回前台仅确认最后一条收件', async () => {
  const hidden = vi
    .spyOn(document, 'hidden', 'get')
    .mockReturnValue(true)
  const put = vi.fn()
  open('/messages', async (url, init) => {
    if (url === '/api/messages?cursor=')
      return Response.json({
        conversations: [
          {
            ...peer,
            last_id: msg.id,
            body: msg.body,
            created_at: msg.created_at,
            mine: false,
            unread: 2,
          },
        ],
        next_cursor: null,
      })
    if (url === '/api/messages/2?cursor=') return Response.json(page)
    if (url === '/api/messages/2/read' && init?.method === 'PUT') {
      put(JSON.parse(String(init.body)), init.keepalive)
      return new Response(null, { status: 204 })
    }
    throw Error(String(url))
  })
  const recent = await screen.findByRole('link', { name: /晚上有空吗/ })
  expect(recent.textContent).toContain('@bob')
  expect(recent.textContent).toContain('2 条未读私信')
  expect(recent.getAttribute('href')).toBe('/messages/2')
  fireEvent.click(recent)
  await screen.findByRole('log')
  await screen.findByText(msg.body)
  expect(put).not.toHaveBeenCalled()
  hidden.mockReturnValue(false)
  fireEvent(document, new Event('visibilitychange'))
  await waitFor(() =>
    expect(put).toHaveBeenCalledExactlyOnceWith({ up_to: 25 }, true),
  )
})

test('发送失败保留草稿和请求编号，成功后清空输入框', async () => {
  const attempts: { body: string; client_id: string }[] = []
  open('/messages/2', async (url, init) => {
    if (url === '/api/messages/2?cursor=')
      return Response.json({ ...page, messages: [] })
    if (url === '/api/messages/2' && init?.method === 'POST') {
      attempts.push(JSON.parse(String(init.body)))
      if (attempts.length === 1) throw Error('timeout')
      return Response.json({ ...msg, sender_id: 1, recipient_id: 2 })
    }
    throw Error(String(url))
  })
  const input = (await screen.findByLabelText(
    '私信内容',
  )) as HTMLTextAreaElement
  fireEvent.change(input, { target: { value: '收到' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await screen.findByRole('alert')
  expect(input.value).toBe('收到')
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await waitFor(() => expect(input.value).toBe(''))
  expect(attempts[0].client_id).toMatch(/^[a-f0-9]{32}$/)
  expect(attempts).toEqual([attempts[0], attempts[0]])
})

test('首条发送后禁用输入，互关时恢复，取消互关后保留草稿', async () => {
  let current = { ...page, messages: [] as (typeof msg)[] }
  const post = vi.fn()
  open('/messages/2', async (url, init) => {
    if (url === '/api/messages/2?cursor=') return Response.json(current)
    if (init?.method === 'POST') {
      post()
      current = restricted
      return Response.json(restricted.messages[0], { status: 201 })
    }
    throw Error(String(url))
  })
  const input = await screen.findByRole<HTMLTextAreaElement>('textbox')
  const button = screen.getByRole<HTMLButtonElement>('button', {
    name: '发送',
  })
  fireEvent.change(input, { target: { value: msg.body } })
  fireEvent.click(button)
  await screen.findByText(hint)
  expect(input.disabled).toBe(true)
  expect(button.disabled).toBe(true)
  current = { ...current, can_send: true }
  refreshPermission()
  await waitFor(() => expect(input.disabled).toBe(false))
  expect(screen.queryByText(hint)).toBeNull()
  fireEvent.change(input, { target: { value: '明天呢' } })
  expect(button.disabled).toBe(false)
  current = restricted
  refreshPermission()
  await screen.findByText(hint)
  expect(input.disabled).toBe(true)
  expect(input.value).toBe('明天呢')
  fireEvent.submit(input.form!)
  expect(post).toHaveBeenCalledTimes(1)
})

test('服务端拒绝过期权限后刷新会话，恢复互关后可继续发送草稿', async () => {
  let current = { ...page, messages: [] as (typeof msg)[] }
  open('/messages/2', async (url, init) => {
    if (url === '/api/messages/2?cursor=') return Response.json(current)
    if (init?.method === 'POST') {
      current = restricted
      return Response.json(
        { error: restricted.send_restriction },
        { status: 403 },
      )
    }
    throw Error(String(url))
  })
  const input = await screen.findByRole<HTMLTextAreaElement>('textbox')
  fireEvent.change(input, { target: { value: '草稿' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await screen.findByText(hint)
  await screen.findByText(msg.body)
  expect(input.disabled).toBe(true)
  current = { ...current, can_send: true }
  refreshPermission()
  await waitFor(() => expect(input.disabled).toBe(false))
  expect(input.value).toBe('草稿')
  expect(screen.queryByText(hint)).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

test.each(['断网', 502, 503, 504])(
  '发送结果不确定（%s）且额度已用完时只允许原请求重试',
  async (status) => {
    const attempts: string[] = []
    open('/messages/2', async (url, init) => {
      if (url === '/api/messages/2?cursor=')
        return Response.json(
          attempts.length ? restricted : { ...page, messages: [] },
        )
      if (init?.method === 'POST') {
        attempts.push(String(init.body))
        if (attempts.length === 1) {
          if (typeof status === 'string') throw Error('timeout')
          return new Response('Gateway error', { status })
        }
        return Response.json(restricted.messages[0])
      }
      throw Error(String(url))
    })
    const input =
      await screen.findByRole<HTMLTextAreaElement>('textbox')
    fireEvent.change(input, { target: { value: msg.body } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await screen.findByRole('alert')
    refreshPermission()
    const retry = await screen.findByRole('button', {
      name: '重试上次发送',
    })
    expect(input.disabled).toBe(true)
    expect(attempts).toHaveLength(1)
    fireEvent.click(retry)
    await waitFor(() => expect(input.value).toBe(''))
    expect(input.disabled).toBe(true)
    expect(attempts).toEqual([attempts[0], attempts[0]])
  },
)

test('发送成功后无需等待会话刷新即可输入下一条，刷新完成保留新草稿', async () => {
  let sent = false
  let finishRefresh!: (response: Response) => void
  const refresh = new Promise<Response>((resolve) => {
    finishRefresh = resolve
  })
  open('/messages/2', async (url, init) => {
    if (url === '/api/messages/2?cursor=')
      return sent ? refresh : Response.json({ ...page, messages: [] })
    if (init?.method === 'POST') {
      sent = true
      return Response.json(restricted.messages[0], { status: 201 })
    }
    throw Error(String(url))
  })
  const input = await screen.findByRole<HTMLTextAreaElement>('textbox')
  const button = screen.getByRole<HTMLButtonElement>('button', {
    name: '发送',
  })
  fireEvent.change(input, { target: { value: msg.body } })
  fireEvent.click(button)
  await waitFor(() => expect(input.value).toBe(''))
  expect(input.readOnly).toBe(false)
  fireEvent.change(input, { target: { value: '下一条草稿' } })
  expect(button.disabled).toBe(false)
  finishRefresh(
    Response.json({ ...page, messages: restricted.messages }),
  )
  await screen.findByText(msg.body)
  expect(input.value).toBe('下一条草稿')
})
