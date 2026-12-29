import {
  infiniteQueryOptions,
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { CornerDownRight, Trash2 } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { Avatar } from '../../components/ui/Avatar'
import {
  request,
  useSession,
  type CommentItem,
  type CommentPage,
  type Post,
} from '../../lib/api'
import { errorText } from '../../lib/messages'
import { ago } from '../../lib/time'
import { toast } from '../../lib/toast'
import { record } from '../feed/history'
import { updatePost } from '../feed/posts'

const rootCommentsOptions = (postID: number) =>
  infiniteQueryOptions({
    queryKey: ['comments', postID],
    queryFn: ({ pageParam }) =>
      request<CommentPage>(
        `/posts/${postID}/comments?cursor=${pageParam || ''}`,
      ),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor,
  })

const repliesOptions = (rootID: number) =>
  infiniteQueryOptions({
    queryKey: ['replies', rootID],
    queryFn: ({ pageParam }) =>
      request<CommentPage>(
        `/comments/${rootID}/replies?cursor=${pageParam || ''}`,
      ),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor,
  })

type ReplyTarget = {
  parentID: number
  rootID: number
  handle: string
}

function ReplyList({
  root,
  open,
  onReply,
  onDelete,
  deleting,
}: {
  root: CommentItem
  open: boolean
  onReply: (target: ReplyTarget) => void
  onDelete: (item: CommentItem) => void
  deleting: boolean
}) {
  const query = useInfiniteQuery({
    ...repliesOptions(root.id),
    enabled: open,
  })
  if (!open) return null
  if (query.isPending) {
    return <p className="mt-2 pl-4 text-xs text-mute">正在加载回复…</p>
  }
  if (query.isError) {
    return (
      <p className="mt-2 pl-4 text-xs text-accent-ink">
        回复加载失败，请稍后重试。
      </p>
    )
  }
  const items = query.data?.pages.flatMap((p) => p.comments) ?? []
  if (!items.length) return null

  return (
    <div className="mt-2 space-y-2 border-l border-line pl-3">
      {items.map((reply) => (
        <div key={reply.id} className="flex gap-2 text-sm">
          <Avatar
            handle={reply.handle}
            src={reply.avatar_url}
            size={20}
          />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2 text-xs">
              <Link
                to={`/u/${reply.handle}`}
                className="font-medium hover:underline"
              >
                @{reply.handle}
              </Link>
              {reply.reply_to && (
                <span className="text-mute">
                  回复 @{reply.reply_to}
                </span>
              )}
              <time dateTime={reply.created_at} className="text-mute">
                {ago(reply.created_at)}
              </time>
              <button
                type="button"
                onClick={() =>
                  onReply({
                    parentID: reply.id,
                    rootID: root.id,
                    handle: reply.handle,
                  })
                }
                className="text-mute hover:text-ink"
              >
                回复
              </button>
              {reply.can_delete && (
                <button
                  type="button"
                  aria-label={`删除评论 ${reply.id}`}
                  disabled={deleting}
                  onClick={() => onDelete(reply)}
                  className="ml-auto text-mute hover:text-ink"
                >
                  <Trash2 size={13} aria-hidden />
                </button>
              )}
            </div>
            <p className="mt-0.5 whitespace-pre-wrap wrap-anywhere">
              {reply.body}
            </p>
          </div>
        </div>
      ))}
      {query.hasNextPage && (
        <button
          type="button"
          disabled={query.isFetchingNextPage}
          onClick={() => query.fetchNextPage()}
          className="text-xs text-accent-ink hover:underline"
        >
          {query.isFetchingNextPage ? '加载中…' : '加载更多回复'}
        </button>
      )}
    </div>
  )
}

export function CommentSection({ post }: { post: Post }) {
  const session = useSession()
  const client = useQueryClient()
  const navigate = useNavigate()
  const location = useLocation()
  const [body, setBody] = useState('')
  const [target, setTarget] = useState<ReplyTarget | null>(null)
  const [openReplies, setOpenReplies] = useState<
    Record<number, boolean>
  >({})

  const commentsQuery = useInfiniteQuery(rootCommentsOptions(post.id))
  const items =
    commentsQuery.data?.pages.flatMap((p) => p.comments) ?? []

  const create = useMutation({
    mutationFn: (payload: { body: string; parent_id?: number }) =>
      request<CommentItem>(`/posts/${post.id}/comments`, {
        method: 'POST',
        json: payload,
      }),
    onSuccess: (created) => {
      record(post, 'deep')
      setBody('')
      const rootID = created.root_id
      setTarget(null)
      if (rootID) {
        setOpenReplies((prev) => ({ ...prev, [rootID]: true }))
        client.invalidateQueries({ queryKey: ['replies', rootID] })
      }
      updatePost(client, post.id, (p) => ({
        ...p,
        comments: (p.comments ?? 0) + 1,
      }))
      client.invalidateQueries({ queryKey: ['comments', post.id] })
    },
    onError: (err) => {
      toast(errorText(err, '评论发送失败，请重试。'))
    },
  })

  const remove = useMutation({
    mutationFn: (item: CommentItem) =>
      request(`/comments/${item.id}`, { method: 'DELETE' }),
    onSuccess: (_data, item) => {
      const removed = item.root_id ? 1 : 1 + item.reply_count
      updatePost(client, post.id, (p) => ({
        ...p,
        comments: Math.max((p.comments ?? 0) - removed, 0),
      }))
      if (item.root_id) {
        client.invalidateQueries({
          queryKey: ['replies', item.root_id],
        })
      } else {
        client.removeQueries({ queryKey: ['replies', item.id] })
      }
      client.invalidateQueries({ queryKey: ['comments', post.id] })
    },
    onError: (err) => {
      toast(errorText(err, '删除评论失败，请重试。'))
    },
  })

  function pickReply(next: ReplyTarget) {
    if (!session) {
      navigate(`/welcome?next=${encodeURIComponent(location.pathname)}`)
      return
    }
    setTarget(next)
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    if (!body.trim() || create.isPending) return
    if (!session) {
      navigate(`/welcome?next=${encodeURIComponent(location.pathname)}`)
      return
    }
    create.mutate(
      target ? { body, parent_id: target.parentID } : { body },
    )
  }

  return (
    <section
      aria-label="评论"
      className="mt-2 space-y-3 border-t border-line pt-3"
    >
      {session ? (
        <form onSubmit={submit} className="space-y-2">
          {target && (
            <div className="flex items-center gap-2 text-xs text-mute">
              <CornerDownRight size={13} aria-hidden />
              <span>正在回复 @{target.handle}</span>
              <button
                type="button"
                onClick={() => setTarget(null)}
                className="text-accent-ink hover:underline"
              >
                取消
              </button>
            </div>
          )}
          <div className="flex gap-2">
            <input
              aria-label={
                target ? `回复 @${target.handle}` : '添加评论'
              }
              value={body}
              onChange={(e) => setBody(e.target.value)}
              placeholder={
                target ? `回复 @${target.handle}…` : '写下你的评论…'
              }
              maxLength={280}
              className="field py-1.5 text-sm"
            />
            <button
              type="submit"
              disabled={!body.trim() || create.isPending}
              className="btn shrink-0 px-3 py-1.5 text-sm"
            >
              {create.isPending ? '发送中…' : target ? '回复' : '评论'}
            </button>
          </div>
        </form>
      ) : (
        <p className="text-xs text-mute">
          <Link
            to={`/welcome?next=${encodeURIComponent(location.pathname)}`}
            className="font-medium text-accent-ink hover:underline"
          >
            登录
          </Link>
          后即可评论或回复。
        </p>
      )}

      {commentsQuery.isPending ? (
        <p className="text-xs text-mute">正在加载评论…</p>
      ) : commentsQuery.isError ? (
        <p className="text-xs text-accent-ink">
          评论加载失败，请稍后重试。
        </p>
      ) : !items.length ? (
        <p className="text-xs text-mute">暂无评论</p>
      ) : (
        <ul className="space-y-3">
          {items.map((c) => {
            const expanded = Boolean(openReplies[c.id])
            return (
              <li key={c.id} className="flex gap-2.5 text-sm">
                <Avatar
                  handle={c.handle}
                  src={c.avatar_url}
                  size={24}
                />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2 text-xs">
                    <Link
                      to={`/u/${c.handle}`}
                      className="font-medium hover:underline"
                    >
                      @{c.handle}
                    </Link>
                    <time dateTime={c.created_at} className="text-mute">
                      {ago(c.created_at)}
                    </time>
                    <button
                      type="button"
                      onClick={() =>
                        pickReply({
                          parentID: c.id,
                          rootID: c.id,
                          handle: c.handle,
                        })
                      }
                      className="text-mute hover:text-ink"
                    >
                      回复
                    </button>
                    {c.can_delete && (
                      <button
                        type="button"
                        aria-label={`删除评论 ${c.id}`}
                        disabled={remove.isPending}
                        onClick={() => remove.mutate(c)}
                        className="ml-auto text-mute hover:text-ink"
                      >
                        <Trash2 size={13} aria-hidden />
                      </button>
                    )}
                  </div>
                  <p className="mt-0.5 whitespace-pre-wrap wrap-anywhere">
                    {c.body}
                  </p>
                  {c.reply_count > 0 && (
                    <button
                      type="button"
                      onClick={() =>
                        setOpenReplies((prev) => ({
                          ...prev,
                          [c.id]: !prev[c.id],
                        }))
                      }
                      className="mt-1 text-xs text-accent-ink hover:underline"
                    >
                      {expanded
                        ? '收起回复'
                        : `查看 ${c.reply_count} 条回复`}
                    </button>
                  )}
                  <ReplyList
                    root={c}
                    open={expanded}
                    onReply={pickReply}
                    onDelete={(item) => remove.mutate(item)}
                    deleting={remove.isPending}
                  />
                </div>
              </li>
            )
          })}
        </ul>
      )}

      {commentsQuery.hasNextPage && (
        <button
          type="button"
          disabled={commentsQuery.isFetchingNextPage}
          onClick={() => commentsQuery.fetchNextPage()}
          className="text-xs text-accent-ink hover:underline"
        >
          {commentsQuery.isFetchingNextPage
            ? '加载中…'
            : '加载更多评论'}
        </button>
      )}
    </section>
  )
}
