import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { clearSession, setSession } from '../../lib/api'
import { listen } from '../../lib/stream'
import { useLive } from './useLive'

vi.mock('../../lib/stream', () => ({ listen: vi.fn() }))

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  clearSession()
})

test('aggregated likes resync one unread badge per burst and cancel queued work on unmount', () => {
  vi.useFakeTimers()
  setSession({
    handle: 'alice',
    token: 'jwt',
    refresh_token: 'ref',
    expires_at: '2099-01-01',
    refresh_expires_at: '2099-01-08',
  })
  const client = new QueryClient()
  client.setQueryData(['unread'], 1)
  const invalidate = vi.spyOn(client, 'invalidateQueries')
  const { unmount } = renderHook(() => useLive(), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>
        {children}
      </QueryClientProvider>
    ),
  })
  const [, event, status] = vi.mocked(listen).mock.calls[0]
  const like = () =>
    event({
      id: '8',
      event: 'like',
      data: '{"post_id":4,"actor":"bob","actor_count":3}',
    })
  act(() => {
    status('live')
    like()
    like()
    like()
  })
  expect(client.getQueryData(['unread'])).toBe(1)
  act(() => vi.advanceTimersByTime(250))
  expect(invalidate).toHaveBeenCalledTimes(3)
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ['unread'] })
  expect(invalidate).toHaveBeenCalledWith({
    queryKey: ['notifications'],
  })
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ['messages'] })
  invalidate.mockClear()
  act(() => {
    event({ id: '', event: 'dm', data: '{"peer_id":2}' })
    event({ id: '', event: 'dm', data: '{"peer_id":3}' })
    vi.advanceTimersByTime(200)
  })
  expect(invalidate).toHaveBeenCalledExactlyOnceWith({
    queryKey: ['messages'],
  })
  act(like)
  unmount()
  vi.advanceTimersByTime(500)
  expect(invalidate).toHaveBeenCalledTimes(1)
})
