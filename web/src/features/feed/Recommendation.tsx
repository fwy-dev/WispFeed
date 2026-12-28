import {
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { More } from '../../components/ui/More'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import { request, type Page } from '../../lib/api'
import { toast } from '../../lib/toast'
import { PostItem } from './PostItem'
import {
  groupSize,
  loadRound,
  recommendedKey,
  type Round,
} from './rank'

export function Recommendation() {
  const client = useQueryClient()
  const [limit, setLimit] = useState(groupSize)
  const [review, setReview] = useState(false)
  const round = useQuery({
    queryKey: recommendedKey,
    queryFn: ({ signal }) => loadRound(signal),
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const data = round.data
  const head = data?.newest ?? 0
  const latest = useQuery({
    queryKey: ['latest-post-id', head],
    enabled: !!data,
    initialData: head,
    queryFn: async ({ signal }) =>
      (await request<Page>('/explore?limit=1', { signal }, 0)).posts[0]
        ?.id ?? 0,
    staleTime: 30000,
    refetchInterval: 30000,
    refetchOnWindowFocus: 'always',
    retry: false,
    gcTime: 0,
  })
  const more = useMutation({
    mutationFn: (current: Round) => loadRound(undefined, current),
  })
  if (!data)
    return round.isError ? (
      <Failed error={round.error} retry={round.refetch} />
    ) : (
      <Skeletons />
    )
  const seen = new Set(data.seen)
  const all = data.pages.flatMap((p) => p.posts)
  const read = all.filter((p) => seen.has(p.id))
  const posts = review ? read : all.filter((p) => !seen.has(p.id))
  const canFetch = !!data.pages.at(-1)?.next_cursor
  const busy = round.isFetching || more.isPending
  const hasMore = limit < posts.length || canFetch
  const visible = posts.slice(0, limit)
  const lastPageHasItems = data.pages
    .at(-1)
    ?.posts.some((p) => seen.has(p.id) === review)
  function goTop() {
    window.scrollTo({ top: 0, behavior: 'instant' })
  }
  function toggleReview() {
    setReview(!review)
    setLimit(groupSize)
    goTop()
  }
  async function refresh() {
    if (busy) return
    const result = await round.refetch()
    if (!result.isSuccess) {
      toast('刷新失败，已保留当前列表。')
      return
    }
    more.reset()
    setLimit(groupSize)
    setReview(false)
    goTop()
  }
  function next() {
    if (busy || !data) return
    if (limit < posts.length) {
      setLimit(limit + groupSize)
      return
    }
    if (!canFetch) return
    more.mutate(data, {
      onSuccess: (nextRound, old) => {
        client.setQueryData<Round>(recommendedKey, (current) => {
          // 下一页在加载时，前几页的点赞、评论和删除仍然可能变化。
          if (
            !current ||
            current.pages.at(-1)?.next_cursor !==
              old.pages.at(-1)?.next_cursor
          )
            return current
          return {
            ...current,
            pages: [...current.pages, nextRound.pages.at(-1)!],
          }
        })
        setLimit(posts.length + groupSize)
      },
    })
  }
  return (
    <>
      <div className="sticky top-[3.75rem] z-10 flex items-center justify-between gap-2 border-b border-line bg-paper/95 px-4 py-2 backdrop-blur">
        {review ? (
          <button
            className="text-sm font-medium text-accent-ink"
            onClick={toggleReview}
            disabled={busy}
          >
            返回推荐
          </button>
        ) : (
          <span className="text-sm text-mute">
            {latest.data > head ? '有新动态' : '为你推荐'}
          </span>
        )}
        <button
          type="button"
          className={
            latest.data > head
              ? 'btn flex items-center gap-1'
              : 'btn-quiet flex items-center gap-1 text-accent-ink'
          }
          onClick={refresh}
          disabled={busy}
        >
          <RefreshCw
            size={15}
            aria-hidden
            className={
              round.isFetching ? 'motion-safe:animate-spin' : ''
            }
          />
          {round.isFetching
            ? '刷新中…'
            : latest.data > head
              ? '查看新动态'
              : '换一批'}
        </button>
      </div>
      {visible.length > 0 ? (
        <ol className="divide-y divide-line border-b border-line">
          {visible.map((post) => (
            <li key={post.id}>
              <PostItem post={post} />
            </li>
          ))}
        </ol>
      ) : (
        <Notice
          title={
            !all.length
              ? '还没有动态'
              : review
                ? '暂无已读记录'
                : canFetch
                  ? '这批动态都看过了'
                  : '最近的动态都看过了'
          }
        >
          {all.length > 0 && !canFetch && (
            <Link to="/explore" className="text-accent-ink">
              去发现查看全部动态
            </Link>
          )}
        </Notice>
      )}
      {hasMore && (
        <More
          pages={{
            hasNextPage: true,
            isFetchingNextPage: busy,
            isFetchNextPageError: more.isError || !lastPageHasItems,
            fetchNextPage: next,
          }}
        />
      )}
      {!hasMore && visible.length > 0 && (
        <p className="py-5 text-center text-sm text-mute">
          {review ? '已读记录到底了' : '暂时没有更多新动态'}
        </p>
      )}
      {!review && read.length > 0 && (
        <div className="pb-8 text-center">
          <button
            type="button"
            className="btn-quiet text-accent-ink"
            disabled={busy}
            onClick={toggleReview}
          >
            回看已读
          </button>
        </div>
      )}
    </>
  )
}
