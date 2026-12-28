import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ChevronRight, Mail, Search } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { Avatar } from '../../components/ui/Avatar'
import { More } from '../../components/ui/More'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import { ApiError, request, type Profile } from '../../lib/api'
import { errorText, handleHint } from '../../lib/messages'
import { ago } from '../../lib/time'
import { formatUnread } from '../notifications/unread'
import { profileOptions } from '../profile/profileOptions'

export type Peer = { id: number; handle: string; avatar_url?: string }
type Conversation = Peer & {
  last_id: number
  body: string
  mine: boolean
  created_at: string
  unread: number
}
type InboxPage = {
  conversations: Conversation[]
  next_cursor: number | null
}

const validHandle = /^[a-z0-9_]{3,20}$/

function UserResult({ user }: { user: Profile }) {
  return (
    <Link
      to={`/u/${user.handle}`}
      className="mt-2 flex items-center gap-3 rounded-xl border border-line p-3 hover:bg-hover"
    >
      <Avatar handle={user.handle} src={user.avatar_url} size={44} />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <strong className="truncate font-semibold">
            @{user.handle}
          </strong>
          {user.followed_by_me && (
            <span className="shrink-0 text-xs text-mute">已关注</span>
          )}
        </div>
        {user.bio && (
          <p className="mt-1 line-clamp-2 text-sm text-mute wrap-anywhere">
            {user.bio}
          </p>
        )}
      </div>
      <ChevronRight
        className="shrink-0 text-mute"
        size={18}
        aria-hidden
      />
    </Link>
  )
}

function UserSearch() {
  // 只保留已提交的用户名，方便从个人主页返回时恢复查找结果。
  const [params, setParams] = useSearchParams()
  const submitted = params.get('user') ?? ''
  const [name, setName] = useState(submitted)
  const handle = name.trim().replace(/^@/, '')
  const active = validHandle.test(submitted) && handle === submitted
  const result = useQuery({
    ...profileOptions(submitted),
    enabled: active,
    retry: false,
  })
  const user = result.data
  const loading = active && result.isFetching
  const missing =
    result.error instanceof ApiError && result.error.status === 404
  return (
    <section className="border-b border-line p-4" aria-label="查找用户">
      <form
        role="search"
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          if (!validHandle.test(handle) || loading) return
          if (active) void result.refetch()
          else setParams({ user: handle }, { replace: true })
        }}
      >
        <input
          type="search"
          aria-label="用户名"
          className="field min-w-0 flex-1 text-sm"
          autoCapitalize="none"
          autoComplete="off"
          spellCheck={false}
          placeholder="输入用户名查找用户"
          value={name}
          pattern="\s*@?[a-z0-9_]{3,20}\s*"
          title={handleHint}
          required
          onChange={(e) => {
            setName(e.target.value)
            if (submitted) setParams({}, { replace: true })
          }}
        />
        <button
          type="submit"
          className="btn flex shrink-0 items-center gap-1.5"
          disabled={!handle || loading}
        >
          <Search size={16} aria-hidden />
          {loading ? '查找中…' : '查找'}
        </button>
      </form>
      {active && (
        <div aria-live="polite" className="mt-4">
          <h2 className="text-sm font-semibold">搜索结果</h2>
          {result.isPaused ? (
            <p role="status" className="mt-2 text-sm text-mute">
              网络已断开，连接恢复后将继续查找。
            </p>
          ) : loading ? (
            <p role="status" className="mt-2 text-sm text-mute">
              正在查找 @{submitted}…
            </p>
          ) : missing ? (
            <p role="status" className="mt-2 text-sm text-mute">
              没有找到 @{submitted}，请检查用户名。
            </p>
          ) : result.isError ? (
            <div
              role="alert"
              className="mt-2 flex items-center justify-between gap-2 text-sm"
            >
              <span>
                {errorText(
                  result.error,
                  '查找失败，请检查网络连接后重试。',
                )}
              </span>
              <button
                type="button"
                className="btn-quiet shrink-0"
                onClick={() => result.refetch()}
              >
                重试
              </button>
            </div>
          ) : (
            user && <UserResult user={user} />
          )}
        </div>
      )}
    </section>
  )
}

export function Inbox() {
  const inbox = useInfiniteQuery({
    queryKey: ['messages', 'inbox'],
    queryFn: ({ pageParam, signal }) =>
      request<InboxPage>(`/messages?cursor=${pageParam || ''}`, {
        signal,
      }),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor,
    refetchOnWindowFocus: true,
    staleTime: 0,
    refetchInterval: 30000,
  })
  const rows = inbox.data?.pages.flatMap((p) => p.conversations) ?? []
  return (
    <>
      <header className="bar">
        <h1>私信</h1>
      </header>
      <UserSearch />
      <h2 className="px-4 pt-4 text-sm font-semibold">最近会话</h2>
      {inbox.isPending ? (
        <Skeletons />
      ) : inbox.isError && !inbox.data ? (
        <Failed error={inbox.error} retry={inbox.refetch} />
      ) : !rows.length ? (
        <Notice title="还没有私信">
          <Mail className="mx-auto my-4" aria-hidden size={28} />
          查找用户名，进入对方的个人主页后点击「私信」。
        </Notice>
      ) : (
        <>
          <ul className="divide-y divide-line">
            {rows.map((row) => (
              <li key={row.id}>
                <Link
                  to={`/messages/${row.id}`}
                  className="flex items-center gap-3 px-4 py-4 hover:bg-hover"
                >
                  <Avatar
                    handle={row.handle}
                    src={row.avatar_url}
                    size={44}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <strong className="truncate font-semibold">
                        @{row.handle}
                      </strong>
                      <time
                        dateTime={row.created_at}
                        className="shrink-0 text-xs text-mute"
                      >
                        {ago(row.created_at)}
                      </time>
                    </div>
                    <div className="mt-1 flex items-center justify-between gap-2">
                      <p
                        className={
                          row.unread
                            ? 'truncate text-sm font-medium'
                            : 'truncate text-sm text-mute'
                        }
                      >
                        {row.mine ? '我：' : ''}
                        {row.body}
                      </p>
                      {!!row.unread && (
                        <span className="rounded-full bg-accent px-2 text-xs text-on-accent">
                          {formatUnread(row.unread)}
                          <span className="sr-only"> 条未读私信</span>
                        </span>
                      )}
                    </div>
                  </div>
                </Link>
              </li>
            ))}
          </ul>
          {inbox.hasNextPage && <More pages={inbox} />}
        </>
      )}
    </>
  )
}
