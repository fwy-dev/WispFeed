import {
  infiniteQueryOptions,
  useInfiniteQuery,
  useMutation,
  useQueryClient,
  type InfiniteData,
} from '@tanstack/react-query'
import {
  AtSign,
  Check,
  Heart,
  MessageCircle,
  Reply,
  UserPlus,
} from 'lucide-react'
import { Link } from 'react-router'
import { More } from '../../components/ui/More'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import {
  request,
  useSession,
  type Note,
  type Notes,
} from '../../lib/api'
import { ago } from '../../lib/time'
import { MAX_UNREAD, unreadOptions } from './unread'

const notesOptions = infiniteQueryOptions({
  queryKey: ['notifications'],
  queryFn: ({ pageParam }) =>
    request<Notes>(`/notifications?cursor=${pageParam || ''}`),
  initialPageParam: 0,
  getNextPageParam: (last) => last.next_cursor,
})

function NoteIcon({ kind }: { kind: Note['kind'] }) {
  if (kind === 'comment') {
    return (
      <MessageCircle
        size={16}
        className="mt-0.5 shrink-0 text-accent-ink"
      />
    )
  }
  if (kind === 'reply') {
    return (
      <Reply size={16} className="mt-0.5 shrink-0 text-accent-ink" />
    )
  }
  if (kind === 'follow') {
    return (
      <UserPlus size={16} className="mt-0.5 shrink-0 text-accent-ink" />
    )
  }
  if (kind === 'mention') {
    return (
      <AtSign size={16} className="mt-0.5 shrink-0 text-accent-ink" />
    )
  }
  return <Heart size={16} className="mt-0.5 shrink-0 text-accent-ink" />
}

function actionLabel(n: Note) {
  switch (n.kind) {
    case 'comment':
      return '评论了你的动态'
    case 'reply':
      return '回复了你的评论'
    case 'follow':
      return '关注了你'
    case 'mention':
      return '在评论中提到了你'
    default: {
      const count = n.actor_count ?? 1
      if (count > 1) {
        return `等 ${count} 人赞了你的动态`
      }
      return '赞了你的动态'
    }
  }
}

export function Notifications() {
  const client = useQueryClient()
  const query = useInfiniteQuery(notesOptions)
  const handle = useSession()?.handle
  const notes = query.data?.pages.flatMap((p) => p.notifications) ?? []
  const hasUnread = notes.some((n) => n.unread)

  const readOne = useMutation({
    mutationFn: (id: number) =>
      request(`/notifications/${id}/read`, { method: 'PUT' }),
    onSuccess: (_data, id) => {
      client.setQueryData<InfiniteData<Notes>>(
        notesOptions.queryKey,
        (data) =>
          data && {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              notifications: page.notifications.map((n) =>
                n.id === id ? { ...n, unread: false } : n,
              ),
            })),
          },
      )
      const current = client.getQueryData<number>(
        unreadOptions.queryKey,
      )
      if (current === undefined || current >= MAX_UNREAD) {
        client.invalidateQueries({ queryKey: unreadOptions.queryKey })
      } else {
        client.setQueryData(
          unreadOptions.queryKey,
          Math.max(current - 1, 0),
        )
      }
    },
  })

  const readAll = useMutation({
    mutationFn: () =>
      request('/notifications/read', {
        method: 'POST',
        json: { all: true },
      }),
    onSuccess: () => {
      client.setQueryData<InfiniteData<Notes>>(
        notesOptions.queryKey,
        (data) =>
          data && {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              notifications: page.notifications.map((n) => ({
                ...n,
                unread: false,
              })),
            })),
          },
      )
      client.setQueryData(unreadOptions.queryKey, 0)
    },
  })

  return (
    <>
      <header className="bar flex items-center justify-between">
        <h1>通知</h1>
        {hasUnread && (
          <button
            type="button"
            disabled={readAll.isPending}
            onClick={() => readAll.mutate()}
            className="btn-quiet py-1 text-xs"
          >
            全部标为已读
          </button>
        )}
      </header>
      {query.isPending ? (
        <Skeletons />
      ) : query.isError ? (
        <Failed error={query.error} retry={query.refetch} />
      ) : !notes.length ? (
        <Notice title="暂无通知">
          有人点赞、评论、回复、提到你或关注你时，你会在这里收到通知。
        </Notice>
      ) : (
        <>
          <ol className="divide-y divide-line border-b border-line">
            {notes.map((n) => (
              <li
                key={n.id}
                className={`flex gap-3 px-4 py-3 text-sm
                  ${n.unread ? 'bg-accent/8' : ''}`}
              >
                <NoteIcon kind={n.kind} />
                <div className="min-w-0 flex-1">
                  <p className="flex items-center gap-2">
                    <span className="min-w-0 wrap-anywhere">
                      <Link
                        to={`/u/${n.actor}`}
                        className="font-medium hover:underline"
                      >
                        @{n.actor}
                      </Link>{' '}
                      {actionLabel(n)}
                    </span>
                    <time
                      dateTime={n.created_at}
                      className="ml-auto shrink-0 text-mute"
                    >
                      {ago(n.created_at)}
                    </time>
                  </p>
                  {n.kind === 'follow' ? (
                    <Link
                      to={`/u/${n.actor}`}
                      className="block truncate text-mute hover:text-ink"
                    >
                      查看个人主页
                    </Link>
                  ) : (
                    <Link
                      to={handle ? `/u/${handle}` : '/explore'}
                      className="block truncate text-mute hover:text-ink"
                    >
                      {n.comment_body?.trim() ||
                        n.body.trim() ||
                        '查看原动态'}
                    </Link>
                  )}
                </div>
                {n.unread && (
                  <button
                    type="button"
                    aria-label={`将通知 ${n.id} 标为已读`}
                    disabled={readOne.isPending}
                    onClick={() => readOne.mutate(n.id)}
                    className="self-center rounded-full p-1 text-mute hover:bg-hover hover:text-ink"
                    title="标为已读"
                  >
                    <Check size={15} aria-hidden />
                  </button>
                )}
              </li>
            ))}
          </ol>
          <More pages={query} />
        </>
      )}
    </>
  )
}
