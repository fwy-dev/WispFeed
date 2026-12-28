import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Flame, Heart, MessageCircle, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { Avatar } from '../../components/ui/Avatar'
import { request, useSession, type Post } from '../../lib/api'
import { ago } from '../../lib/time'
import { CommentSection } from '../comments/CommentSection'
import { PostMedia } from './PostMedia'
import { useReading } from './attention'
import { record } from './history'
import { recommendedKey, type Round } from './rank'
import { ImmersiveVideo } from '../shorts/ImmersiveVideo'
import { useLike } from './posts'

function DeletePost({ post }: { post: Post }) {
  const client = useQueryClient()
  const remove = useMutation({
    mutationFn: () =>
      request(`/posts/${post.id}`, { method: 'DELETE' }),
    onSuccess: () => {
      client.setQueryData<Round>(
        recommendedKey,
        (data) =>
          data && {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              posts: page.posts.filter((p) => p.id !== post.id),
            })),
          },
      )
      return Promise.all(
        [
          ['posts'],
          ['user', post.handle],
          ['unread'],
          ['notifications'],
        ].map((queryKey) =>
          client.invalidateQueries(
            queryKey[0] === 'posts'
              ? {
                  queryKey,
                  predicate: (q) => q.queryKey[1] !== recommendedKey[1],
                }
              : { queryKey },
          ),
        ),
      )
    },
  })
  return (
    <button
      type="button"
      aria-label="删除动态"
      title="删除动态"
      className="ml-auto shrink-0 rounded-full p-1 text-mute hover:bg-hover hover:text-ink"
      disabled={remove.isPending}
      onClick={() => {
        if (
          window.confirm(
            '确定删除这条动态和全部附件吗？删除后无法恢复。',
          )
        )
          remove.mutate()
      }}
    >
      <Trash2 size={15} aria-hidden />
      {remove.isError && <span role="alert">删除失败，请重试。</span>}
    </button>
  )
}

export function PostItem({ post }: { post: Post }) {
  const session = useSession()
  const navigate = useNavigate()
  const location = useLocation()
  const like = useLike()
  const reading = useReading(post)
  const [playing, setPlaying] = useState<Post['media'][number] | null>(
    null,
  )
  const [showComments, setShowComments] = useState(false)
  const commentCount = post.comments ?? 0
  return (
    <article className="flex gap-3 px-4 pt-3.5 pb-2">
      <Avatar handle={post.handle} src={post.avatar_url} />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 text-sm">
          <Link
            to={`/u/${post.handle}`}
            className="truncate font-medium hover:underline"
          >
            @{post.handle}
          </Link>
          <time dateTime={post.created_at} className="text-mute">
            {ago(post.created_at)}
          </time>
          {session?.handle === post.handle && (
            <DeletePost post={post} />
          )}
        </div>
        <div ref={reading}>
          {post.body.trim() && (
            <p className="mt-0.5 whitespace-pre-wrap wrap-anywhere">
              {post.body}
            </p>
          )}
          {post.media.length > 0 && (
            <PostMedia
              media={post.media}
              handle={post.handle}
              onPlay={setPlaying}
              onZoom={() => record(post, 'deep')}
            />
          )}
        </div>
        {playing && (
          <ImmersiveVideo
            post={post}
            video={playing}
            close={() => setPlaying(null)}
          />
        )}
        <div className="flex items-center gap-3">
          <button
            onClick={() => {
              if (!session) {
                navigate(
                  `/welcome?next=${encodeURIComponent(location.pathname)}`,
                )
                return
              }
              like.mutate(post)
            }}
            aria-pressed={post.liked}
            aria-label={`点赞，共 ${post.likes} 个赞`}
            className={`-ml-2 flex items-center gap-1.5 rounded-full
              px-2 py-1 text-sm tabular-nums hover:bg-hover
              ${post.liked ? 'text-accent-ink' : 'text-mute'}`}
          >
            <Heart
              size={16}
              fill={post.liked ? 'currentColor' : 'none'}
              className={post.liked ? 'motion-safe:animate-pop' : ''}
            />
            {post.likes}
          </button>
          <button
            type="button"
            onClick={() => setShowComments((open) => !open)}
            aria-expanded={showComments}
            aria-label={`评论，共 ${commentCount} 条`}
            className={`flex items-center gap-1.5 rounded-full px-2 py-1
              text-sm tabular-nums hover:bg-hover
              ${showComments ? 'text-ink' : 'text-mute'}`}
          >
            <MessageCircle size={16} aria-hidden />
            {commentCount}
          </button>
          {typeof post.hot_score === 'number' && post.hot_score > 0 && (
            <span
              className="ml-auto flex items-center gap-1 text-xs text-accent-ink tabular-nums"
              title="近期热度"
            >
              <Flame size={14} aria-hidden />
              {post.hot_score}
            </span>
          )}
        </div>
        {showComments && <CommentSection post={post} />}
      </div>
    </article>
  )
}
