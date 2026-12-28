import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import {
  ChevronDown,
  ChevronUp,
  Heart,
  MessageCircle,
  Play,
  Volume2,
  VolumeX,
  X,
} from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { Avatar } from '../../components/ui/Avatar'
import { Failed, Notice } from '../../components/ui/Notice'
import {
  request,
  useSession,
  type Attachment,
  type Page,
  type Post,
} from '../../lib/api'
import { ago } from '../../lib/time'
import { CommentSection } from '../comments/CommentSection'
import { VideoProgress } from './VideoProgress'
import { useViewing } from '../feed/attention'
import { shortsOptions, useLike } from '../feed/posts'

const checkInterval = 10_000

// 全站视频包含未关注的作者。只检查最新一条，避免重拉历史页、顶走正在看的视频。
function useNewVideo(firstId: number) {
  const { data } = useQuery({
    queryKey: ['latest-video-id', firstId],
    enabled: firstId > 0,
    initialData: firstId,
    staleTime: checkInterval,
    gcTime: 0,
    refetchInterval: checkInterval,
    refetchOnWindowFocus: 'always',
    refetchOnReconnect: 'always',
    retry: false,
    queryFn: async ({ signal }) => {
      const page = await request<Page>(
        '/explore/videos?limit=1',
        { signal },
        0,
      )
      return page.posts[0]?.id ?? 0
    },
  })
  return data > firstId
}

type ShortEntry = {
  post: Post
  video: Attachment
}

function primaryVideo(post: Post): Attachment | undefined {
  return post.media.find((m) => m.media_type === 'video')
}

// 仅挂载在当前激活项 ±1 窗口内的播放器实例；切走后立即暂停，切入后按需播放。
function ShortPlayer({
  post,
  video,
  active,
  muted,
  paused,
  fromFeed,
  onTogglePause,
}: {
  post: Post
  video: Attachment
  active: boolean
  muted: boolean
  paused: boolean
  fromFeed: boolean
  onTogglePause: () => void
}) {
  const ref = useViewing(
    post,
    video.media_id,
    active && !paused,
    fromFeed,
  )
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.muted = muted
    if (active && !paused) {
      const p = el.play?.()
      if (p && typeof p.catch === 'function') {
        p.catch(() => {})
      }
    } else {
      el.pause?.()
    }
  }, [active, muted, paused, ref])

  if (failed) {
    return (
      <div className="grid size-full place-items-center bg-black px-6 text-center text-sm text-white/80">
        <div>
          <p>视频播放失败。</p>
          <a
            href={video.url}
            download
            className="mt-2 inline-block text-accent underline"
          >
            下载视频
          </a>
        </div>
      </div>
    )
  }

  return (
    <div className="relative size-full bg-black">
      <video
        ref={ref}
        data-testid="short-video"
        data-post-id={post.id}
        aria-label={`@${post.handle} 的短视频`}
        src={video.url}
        poster={video.cover_url}
        preload={active ? 'auto' : 'metadata'}
        loop
        playsInline
        muted={muted}
        onClick={onTogglePause}
        onError={() => setFailed(true)}
        className="size-full cursor-pointer object-contain"
      />
      {active && <VideoProgress video={ref} />}
      {active && paused && (
        <button
          type="button"
          aria-label="继续播放"
          onClick={onTogglePause}
          className="absolute inset-0 m-auto grid size-14 place-items-center rounded-full bg-black/55 text-white transition hover:bg-black/75"
        >
          <Play size={26} fill="currentColor" aria-hidden />
        </button>
      )}
    </div>
  )
}

// 竖屏短视频滑屏页：每个滑屏项保留等高占位槽位避免滚动跳动，同时仅虚拟挂载 active ± 1 范围内的 <video>。
export function Shorts({
  entry,
  close,
}: { entry?: ShortEntry; close?: () => void } = {}) {
  const [pinned, setPinned] = useState(!!entry)
  const session = useSession()
  const navigate = useNavigate()
  const location = useLocation()
  const like = useLike()
  const client = useQueryClient()
  const query = useInfiniteQuery({
    ...shortsOptions,
    // 空列表没有播放现场，第一条视频到来时直接展示。
    refetchInterval: (q) =>
      q.state.data?.pages[0]?.posts.length === 0
        ? checkInterval
        : false,
    refetchOnWindowFocus: (q) =>
      q.state.data?.pages[0]?.posts.length === 0 ? 'always' : false,
    refetchOnReconnect: (q) =>
      q.state.data?.pages[0]?.posts.length ? false : 'always',
  })
  const firstId = query.data?.pages[0]?.posts[0]?.id ?? 0
  const hasNewVideo = useNewVideo(firstId)
  const scrollerRef = useRef<HTMLDivElement | null>(null)

  const [activeIndex, setActiveIndex] = useState(0)
  const [muted, setMuted] = useState(true)
  const [pausedPostId, setPausedPostId] = useState<number | null>(null)
  const [commentPostId, setCommentPostId] = useState<number | null>(
    null,
  )

  const videos: ShortEntry[] = (
    query.data?.pages.flatMap((page) => page.posts) ?? []
  ).flatMap((post) => {
    const video = primaryVideo(post)
    return video ? [{ post, video }] : []
  })

  const items =
    pinned && entry
      ? [
          entry,
          ...videos.filter((item) => item.post.id !== entry.post.id),
        ]
      : videos
  const clampedIndex =
    items.length > 0 ? Math.min(activeIndex, items.length - 1) : 0
  const openCommentEntry =
    commentPostId != null
      ? (items.find((entry) => entry.post.id === commentPostId) ?? null)
      : null

  // 接近列表末尾时自动预拉下一页视频流
  useEffect(() => {
    if (
      items.length > 0 &&
      clampedIndex >= items.length - 2 &&
      query.hasNextPage &&
      !query.isFetching &&
      !query.isError
    ) {
      query.fetchNextPage()
    }
  }, [clampedIndex, items.length, query])

  function showNewVideos() {
    setPinned(false)
    setActiveIndex(0)
    setPausedPostId(null)
    setCommentPostId(null)
    scrollerRef.current?.scrollTo?.({ top: 0, behavior: 'instant' })
    client.resetQueries({ queryKey: shortsOptions.queryKey })
  }

  function goTo(next: number) {
    if (!items.length) return
    const bounded = Math.max(0, Math.min(items.length - 1, next))
    setActiveIndex(bounded)
    setPausedPostId(null)
    const el = scrollerRef.current
    if (
      el &&
      el.clientHeight > 0 &&
      typeof el.scrollTo === 'function'
    ) {
      el.scrollTo({
        top: bounded * el.clientHeight,
        behavior: 'smooth',
      })
    }
  }

  // 支持方向键 / j / k 快速上下切换与 m 静音切换
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      const target = e.target as HTMLElement | null
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.isContentEditable)
      ) {
        return
      }
      if (e.key === 'Escape' && openCommentEntry) {
        e.preventDefault()
        setCommentPostId(null)
        return
      }
      if (openCommentEntry) return
      if (e.key === 'ArrowDown' || e.key === 'j') {
        e.preventDefault()
        setActiveIndex((cur) => {
          const bounded = Math.min(
            Math.max(items.length - 1, 0),
            cur + 1,
          )
          const el = scrollerRef.current
          if (
            el &&
            el.clientHeight > 0 &&
            typeof el.scrollTo === 'function'
          ) {
            el.scrollTo({
              top: bounded * el.clientHeight,
              behavior: 'smooth',
            })
          }
          return bounded
        })
        setPausedPostId(null)
      } else if (e.key === 'ArrowUp' || e.key === 'k') {
        e.preventDefault()
        setActiveIndex((cur) => {
          const bounded = Math.max(0, cur - 1)
          const el = scrollerRef.current
          if (
            el &&
            el.clientHeight > 0 &&
            typeof el.scrollTo === 'function'
          ) {
            el.scrollTo({
              top: bounded * el.clientHeight,
              behavior: 'smooth',
            })
          }
          return bounded
        })
        setPausedPostId(null)
      } else if (e.key === 'm' || e.key === 'M') {
        setMuted((prev) => !prev)
      } else if (e.key === 'Escape') {
        setCommentPostId(null)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [items.length, openCommentEntry])

  function handleScroll() {
    const el = scrollerRef.current
    if (!el || el.clientHeight <= 0 || !items.length) return
    const next = Math.max(
      0,
      Math.min(
        items.length - 1,
        Math.round(el.scrollTop / el.clientHeight),
      ),
    )
    if (next !== clampedIndex) {
      setActiveIndex(next)
      setPausedPostId(null)
    }
  }

  if (query.isPending && !entry) {
    return (
      <div className="grid h-[calc(100dvh-4rem)] place-items-center bg-black text-sm text-white/75 sm:h-dvh">
        正在加载短视频…
      </div>
    )
  }

  if (query.isError && !entry) {
    return <Failed error={query.error} retry={query.refetch} />
  }

  if (!items.length) {
    return (
      <>
        <header className="bar">
          <h1>短视频</h1>
        </header>
        <Notice title="暂无短视频">
          发布含有 MP4 视频的动态，就能在这里上下滑动观看。
        </Notice>
      </>
    )
  }

  return (
    <div
      className={
        entry
          ? 'relative h-dvh bg-black text-white'
          : 'relative h-[calc(100dvh-4rem)] bg-black text-white sm:h-dvh'
      }
    >
      <header className="pointer-events-none absolute inset-x-0 top-0 z-10 flex items-center justify-between bg-gradient-to-b from-black/70 to-transparent px-4 py-3">
        <div className="flex items-center gap-2">
          {close && (
            <button
              type="button"
              aria-label="返回动态"
              onClick={close}
              className="pointer-events-auto grid size-9 place-items-center rounded-full bg-black/55 hover:bg-black/80"
            >
              <X size={20} aria-hidden />
            </button>
          )}
          <h1 className="text-base font-semibold text-white">短视频</h1>
          <span className="rounded-full bg-white/15 px-2 py-0.5 text-xs tabular-nums">
            {clampedIndex + 1} / {items.length}
          </span>
        </div>
        <button
          type="button"
          aria-label={muted ? '取消静音' : '静音'}
          onClick={() => setMuted((prev) => !prev)}
          className="pointer-events-auto flex items-center gap-1.5 rounded-full bg-black/50 px-3 py-1.5 text-xs font-medium text-white hover:bg-black/75"
        >
          {muted ? (
            <VolumeX size={15} aria-hidden />
          ) : (
            <Volume2 size={15} aria-hidden />
          )}
          {muted ? '已静音' : '已开启声音'}
        </button>
      </header>

      {hasNewVideo && (
        <div
          role="status"
          className="pointer-events-none absolute inset-x-0 top-16 z-10 flex justify-center"
        >
          <button
            type="button"
            onClick={showNewVideos}
            className="btn pointer-events-auto flex items-center gap-1 shadow-md motion-safe:animate-drop"
          >
            <ChevronUp size={16} aria-hidden />
            查看新视频
          </button>
        </div>
      )}

      <div
        ref={scrollerRef}
        data-testid="shorts-scroller"
        onScroll={handleScroll}
        className="h-full snap-y snap-mandatory overflow-y-scroll scroll-smooth"
      >
        {items.map(({ post, video }, index) => {
          const isActive = index === clampedIndex
          const mounted = Math.abs(index - clampedIndex) <= 1
          const commentCount = post.comments ?? 0
          return (
            <section
              key={post.id}
              data-short-index={index}
              data-post-id={post.id}
              data-active={isActive ? 'true' : 'false'}
              aria-label={`第 ${index + 1} 个视频，作者 @${post.handle}`}
              className="relative h-full w-full shrink-0 snap-start snap-always overflow-hidden bg-black"
            >
              {mounted ? (
                <ShortPlayer
                  post={post}
                  video={video}
                  active={isActive}
                  muted={muted}
                  paused={
                    pausedPostId === post.id || !!openCommentEntry
                  }
                  fromFeed={
                    entry?.post.id === post.id &&
                    entry.video.media_id === video.media_id
                  }
                  onTogglePause={() =>
                    setPausedPostId((cur) =>
                      cur === post.id ? null : post.id,
                    )
                  }
                />
              ) : (
                <div
                  data-testid="short-placeholder"
                  className="grid size-full place-items-center bg-neutral-950"
                >
                  {video.cover_url ? (
                    <img
                      src={video.cover_url}
                      alt=""
                      loading="lazy"
                      className="size-full object-contain opacity-80"
                    />
                  ) : (
                    <Play
                      size={36}
                      aria-hidden
                      className="text-white/25"
                    />
                  )}
                </div>
              )}

              <div className="pointer-events-none absolute inset-x-0 bottom-0 h-44 bg-gradient-to-t from-black/85 via-black/40 to-transparent" />

              <div className="absolute right-16 bottom-16 left-4 z-10 space-y-2">
                <div className="flex items-center gap-2.5">
                  <Link
                    to={`/u/${post.handle}`}
                    className="flex items-center gap-2 hover:underline"
                  >
                    <Avatar
                      handle={post.handle}
                      src={post.avatar_url}
                      size={36}
                    />
                    <span className="text-sm font-semibold text-white">
                      @{post.handle}
                    </span>
                  </Link>
                  <time
                    dateTime={post.created_at}
                    className="text-xs text-white/70"
                  >
                    {ago(post.created_at)}
                  </time>
                </div>
                {post.body.trim() && (
                  <p className="line-clamp-3 text-sm whitespace-pre-wrap text-white/95 wrap-anywhere">
                    {post.body}
                  </p>
                )}
              </div>

              <div className="absolute right-3 bottom-16 z-10 flex flex-col items-center gap-3">
                <button
                  type="button"
                  aria-pressed={post.liked}
                  aria-label={`点赞，共 ${post.likes} 个赞`}
                  onClick={() => {
                    if (!session) {
                      navigate(
                        `/welcome?next=${encodeURIComponent(location.pathname)}`,
                      )
                      return
                    }
                    like.mutate(post)
                  }}
                  className={`flex flex-col items-center gap-0.5 rounded-full bg-black/45 px-2.5 py-2 text-xs tabular-nums hover:bg-black/70 ${
                    post.liked ? 'text-accent' : 'text-white'
                  }`}
                >
                  <Heart
                    size={20}
                    fill={post.liked ? 'currentColor' : 'none'}
                    aria-hidden
                  />
                  <span>{post.likes}</span>
                </button>

                <button
                  type="button"
                  aria-label={`评论，共 ${commentCount} 条`}
                  onClick={() => setCommentPostId(post.id)}
                  className="flex flex-col items-center gap-0.5 rounded-full bg-black/45 px-2.5 py-2 text-xs text-white tabular-nums hover:bg-black/70"
                >
                  <MessageCircle size={20} aria-hidden />
                  <span>{commentCount}</span>
                </button>

                <div className="mt-1 flex flex-col gap-1.5">
                  <button
                    type="button"
                    aria-label="上一个视频"
                    disabled={clampedIndex === 0}
                    onClick={() => goTo(clampedIndex - 1)}
                    className="grid size-9 place-items-center rounded-full bg-black/45 text-white hover:bg-black/70 disabled:opacity-35"
                  >
                    <ChevronUp size={18} aria-hidden />
                  </button>
                  <button
                    type="button"
                    aria-label="下一个视频"
                    disabled={clampedIndex >= items.length - 1}
                    onClick={() => goTo(clampedIndex + 1)}
                    className="grid size-9 place-items-center rounded-full bg-black/45 text-white hover:bg-black/70 disabled:opacity-35"
                  >
                    <ChevronDown size={18} aria-hidden />
                  </button>
                </div>
              </div>
            </section>
          )
        })}
      </div>

      {openCommentEntry && (
        <div
          role="dialog"
          aria-label="视频评论"
          className="absolute inset-x-0 bottom-0 z-20 flex max-h-[68%] flex-col rounded-t-2xl border-t border-line bg-paper text-ink shadow-2xl"
        >
          <div className="flex items-center justify-between border-b border-line px-4 py-3">
            <h2 className="text-sm font-semibold">
              评论 · @{openCommentEntry.post.handle}
            </h2>
            <button
              type="button"
              aria-label="关闭评论"
              onClick={() => setCommentPostId(null)}
              className="rounded-full p-1 text-mute hover:bg-hover hover:text-ink"
            >
              <X size={18} aria-hidden />
            </button>
          </div>
          <div className="overflow-y-auto px-4 pb-4">
            <CommentSection post={openCommentEntry.post} />
          </div>
        </div>
      )}
    </div>
  )
}
