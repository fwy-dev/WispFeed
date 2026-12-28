import {
  type InfiniteData,
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { ArrowLeft, ArrowDown, Send } from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router'
import { Avatar } from '../../components/ui/Avatar'
import { Failed, Skeletons, NotFound } from '../../components/ui/Notice'
import { ApiError, request, useSession } from '../../lib/api'
import { apiMessage, errorText } from '../../lib/messages'
import { newRequestId } from '../../lib/requestId'
import type { Peer } from './Inbox'

type Message = {
  id: number
  sender_id: number
  recipient_id: number
  body: string
  created_at: string
}
type ChatPage = {
  peer: Peer
  can_send: boolean
  send_restriction?: string
  messages: Message[]
  next_cursor: number | null
}

// 断网或网关报错时，消息可能已经提交。即使额度已用完，也允许重试原请求。
function deliveryUncertain(error: Error) {
  return (
    !(error instanceof ApiError) ||
    [502, 503, 504].includes(error.status)
  )
}

export function Thread() {
  const { peer } = useParams()
  const me = useSession()
  const id = Number(peer)
  if (!Number.isSafeInteger(id) || id <= 0) return <NotFound />
  return <Chat key={`${me?.handle}:${id}`} peer={id} />
}

function Chat({ peer }: { peer: number }) {
  const endpoint = `/messages/${peer}`
  const threadKey = ['messages', 'thread', peer]
  const client = useQueryClient()
  const query = useInfiniteQuery({
    queryKey: threadKey,
    queryFn: ({ pageParam, signal }) =>
      request<ChatPage>(`${endpoint}?cursor=${pageParam || ''}`, {
        signal,
      }),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor,
    staleTime: 0,
    refetchOnWindowFocus: true,
    refetchInterval: 30000,
  })
  const [text, setText] = useState('')
  const [key, setKey] = useState('')
  const [bottom, setBottom] = useState(true)
  const [visible, setVisible] = useState(!document.hidden)
  const scroll = useRef<HTMLDivElement>(null)
  const editing = useRef<HTMLTextAreaElement>(null)
  const marked = useRef(0)
  const last = useRef(0)
  const page = query.data?.pages[0]
  const user = page?.peer
  const blocked = page?.can_send === false
  const rows =
    query.data?.pages.flatMap((p) => p.messages).reverse() ?? []
  const newest = rows.at(-1)
  const incoming = rows.findLast((m) => m.sender_id === peer)?.id ?? 0

  useEffect(() => {
    const change = () => setVisible(!document.hidden)
    document.addEventListener('visibilitychange', change)
    return () =>
      document.removeEventListener('visibilitychange', change)
  }, [])
  function goEnd() {
    const el = scroll.current
    if (el) el.scrollTop = el.scrollHeight
  }
  useLayoutEffect(() => {
    if (newest && newest.id !== last.current) {
      if (bottom || newest.sender_id !== peer) goEnd()
      last.current = newest.id
    }
  }, [newest, peer, bottom])

  // 只确认当前会话已经展示的最高收件 ID。后台标签和翻阅历史时保留未读。
  useEffect(() => {
    if (!visible || !bottom || !incoming || incoming <= marked.current)
      return
    marked.current = incoming
    void request(endpoint + '/read', {
      method: 'PUT',
      // 快速刷新或离开对话时允许已经发出的已读确认完成。
      keepalive: true,
      json: { up_to: incoming },
    })
      .then(() => {
        client.invalidateQueries({ queryKey: ['messages', 'unread'] })
        client.invalidateQueries({ queryKey: ['messages', 'inbox'] })
      })
      .catch(() => {
        if (marked.current === incoming) marked.current = 0
      })
  }, [bottom, visible, incoming, endpoint, client, query.dataUpdatedAt])

  const send = useMutation({
    mutationFn: ({
      body,
      client_id,
    }: {
      body: string
      client_id: string
    }) =>
      request<Message>(endpoint, {
        method: 'POST',
        json: { body, client_id },
      }),
    onSuccess: () => {
      setText('')
      setKey('')
      editing.current?.focus()
      goEnd()
      void client.invalidateQueries({ queryKey: ['messages'] })
    },
    onError: (error) => {
      if (!(error instanceof ApiError && error.status === 403)) return
      // 其他设备可能已用掉额度。先禁用输入，再从主库刷新权限和历史。
      client.setQueryData<InfiniteData<ChatPage>>(
        threadKey,
        (old) =>
          old && {
            ...old,
            pages: [
              {
                ...old.pages[0],
                can_send: false,
                send_restriction: 'mutual_follow_required',
              },
              ...old.pages.slice(1),
            ],
          },
      )
      void client.invalidateQueries({ queryKey: ['messages'] })
    },
  })
  const count = [...text.trim()].length
  const canSend =
    !blocked && count > 0 && count <= 1000 && !send.isPending
  function submit() {
    if (!canSend) return
    // 同一草稿失败重试用同一键，编辑后再生成新键。
    const client_id = key || newRequestId()
    setKey(client_id)
    send.mutate({ body: text.trim(), client_id })
  }
  if (!user)
    return query.isError ? (
      <Failed error={query.error} retry={query.refetch} />
    ) : (
      <Skeletons />
    )
  return (
    <section className="flex h-[calc(100dvh-4rem)] flex-col sm:h-dvh">
      <header className="bar flex items-center gap-3">
        <Link
          to="/messages"
          className="rounded-full p-1.5 hover:bg-hover"
          aria-label="返回私信"
        >
          <ArrowLeft size={20} />
        </Link>
        <Link
          to={`/u/${user.handle}`}
          className="flex min-w-0 items-center gap-2 hover:underline"
        >
          <Avatar
            handle={user.handle}
            src={user.avatar_url}
            size={32}
          />
          <h1 className="truncate">@{user.handle}</h1>
        </Link>
      </header>
      <div
        ref={scroll}
        role="log"
        aria-label="聊天记录"
        onScroll={(e) => {
          const el = e.currentTarget
          setBottom(
            el.scrollHeight - el.scrollTop - el.clientHeight < 36,
          )
        }}
        className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-4"
      >
        {query.hasNextPage && (
          <button
            type="button"
            className="btn-quiet mx-auto block text-xs text-mute"
            disabled={query.isFetchingNextPage}
            onClick={() => query.fetchNextPage()}
          >
            {query.isFetchingNextPage ? '加载中…' : '查看更早的消息'}
          </button>
        )}
        {query.isError && (
          <button
            className="btn-quiet mx-auto block"
            onClick={() => query.refetch()}
          >
            加载失败，点击重试
          </button>
        )}
        {!rows.length && (
          <p className="mt-10 text-center text-sm text-mute">
            和 @{user.handle} 打个招呼吧
          </p>
        )}
        {rows.map((m) => {
          const mine = m.sender_id !== peer
          return (
            <div
              key={m.id}
              className={
                mine
                  ? 'flex flex-col items-end'
                  : 'flex flex-col items-start'
              }
            >
              <p
                className={`max-w-[82%] rounded-2xl px-3.5 py-2 whitespace-pre-wrap wrap-anywhere ${mine ? 'rounded-br-sm bg-accent text-on-accent' : 'rounded-bl-sm bg-hover'}`}
              >
                <span className="sr-only">
                  {mine ? '我' : user.handle}：
                </span>
                {m.body}
              </p>
              <time
                className="mt-1 text-[11px] text-mute"
                dateTime={m.created_at}
              >
                {new Date(m.created_at).toLocaleString('zh-CN', {
                  month: 'numeric',
                  day: 'numeric',
                  hour: '2-digit',
                  minute: '2-digit',
                  hour12: false,
                })}
              </time>
            </div>
          )
        })}
      </div>
      {!bottom && (
        <button
          className="btn-quiet mx-auto mb-2 flex items-center gap-1 text-xs"
          onClick={goEnd}
        >
          <ArrowDown size={15} />
          回到最新消息
        </button>
      )}
      <form
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
        className="border-t border-line p-3"
      >
        {blocked && (
          <p role="status" className="mb-2 text-sm text-mute">
            {apiMessage(403, page.send_restriction)}
          </p>
        )}
        {send.isError &&
          !(
            send.error instanceof ApiError && send.error.status === 403
          ) && (
            <p role="alert" className="mb-2 text-sm text-accent-ink">
              {errorText(send.error, '发送失败，请重试。')}
              {blocked && deliveryUncertain(send.error) && (
                <button
                  type="button"
                  className="btn-quiet"
                  onClick={() => send.mutate(send.variables)}
                >
                  重试上次发送
                </button>
              )}
            </p>
          )}
        <div className="flex items-end gap-2">
          <textarea
            ref={editing}
            aria-label="私信内容"
            rows={1}
            disabled={blocked}
            readOnly={send.isPending}
            className="field max-h-36 min-w-0 flex-1 resize-none rounded-2xl bg-hover py-2 field-sizing-content"
            value={text}
            onChange={(e) => {
              setText(e.target.value)
              setKey('')
              send.reset()
            }}
            onKeyDown={(e) => {
              if (
                e.key === 'Enter' &&
                !e.shiftKey &&
                !e.nativeEvent.isComposing &&
                !window.matchMedia?.('(pointer: coarse)').matches
              ) {
                e.preventDefault()
                submit()
              }
            }}
            placeholder="输入消息…"
          />
          <button
            type="submit"
            className="btn flex items-center gap-1 py-2"
            disabled={!canSend}
          >
            <Send aria-hidden size={16} />
            {send.isPending ? '发送中…' : '发送'}
          </button>
        </div>
        {count > 900 && (
          <p className="mt-1 text-right text-xs text-mute">
            {count}/1000
          </p>
        )}
      </form>
    </section>
  )
}
