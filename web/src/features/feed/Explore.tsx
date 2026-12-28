import {
  infiniteQueryOptions,
  useInfiniteQuery,
} from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { Notice } from '../../components/ui/Notice'
import {
  request,
  useSession,
  type HotPage,
  type LikesCursor,
  type LikesPage,
} from '../../lib/api'
import { PostList } from './PostList'
import { latestOptions } from './posts'

type Tab = 'latest' | 'hot' | 'likes'

// 点赞榜采用 (cursor_likes, cursor_id) 双字段游标，同赞数翻页不重复不漏项。
const likesOptions = infiniteQueryOptions({
  queryKey: ['posts', 'explore-likes'],
  queryFn: ({ pageParam }) => {
    const query = pageParam
      ? `?cursor_likes=${pageParam.likes}&cursor_id=${pageParam.id}`
      : ''
    return request<LikesPage>(`/explore/likes${query}`)
  },
  initialPageParam: null as LikesCursor | null,
  getNextPageParam: (last) => last.next_cursor,
})

type HotCursor =
  | { kind: 'window'; asOf: number; offset: number }
  | { kind: 'fallback'; cursor: LikesCursor }

// 热榜优先按分钟快照 (as_of + offset) 稳定翻页；窗口无数据时自动承接降级双字段游标。
const hotOptions = infiniteQueryOptions({
  queryKey: ['posts', 'explore-hot'],
  queryFn: ({ pageParam }) => {
    if (!pageParam) return request<HotPage>('/explore/hot')
    if (pageParam.kind === 'window') {
      return request<HotPage>(
        `/explore/hot?as_of=${pageParam.asOf}&offset=${pageParam.offset}`,
      )
    }
    return request<HotPage>(
      `/explore/hot?cursor_likes=${pageParam.cursor.likes}&cursor_id=${pageParam.cursor.id}`,
    )
  },
  initialPageParam: null as HotCursor | null,
  getNextPageParam: (last): HotCursor | null => {
    if (!last.has_more) return null
    if (last.source === 'window' && last.next_offset != null) {
      return {
        kind: 'window',
        asOf: last.as_of,
        offset: last.next_offset,
      }
    }
    if (last.source === 'fallback' && last.next_cursor) {
      return { kind: 'fallback', cursor: last.next_cursor }
    }
    return null
  },
})

function LatestTab() {
  const query = useInfiniteQuery(latestOptions)
  return (
    <PostList
      query={query}
      empty={
        <Notice title="还没有人发布动态">
          来分享第一条文字、图片或短视频动态吧。
        </Notice>
      }
    />
  )
}

function HotTab() {
  const query = useInfiniteQuery(hotOptions)
  return (
    <PostList
      query={query}
      empty={
        <Notice title="暂无热门动态">
          这里会展示过去一小时内获得点赞和评论的热门动态。
        </Notice>
      }
    />
  )
}

function LikesTab() {
  const query = useInfiniteQuery(likesOptions)
  return (
    <PostList
      query={query}
      empty={
        <Notice title="暂无获赞动态">
          这里会按点赞数展示大家喜欢的动态。
        </Notice>
      }
    />
  )
}

const tabs: { id: Tab; label: string }[] = [
  { id: 'latest', label: '最新' },
  { id: 'hot', label: '热门' },
  { id: 'likes', label: '点赞榜' },
]

// 全站探索流：支持最新、近 1 小时热榜（快照分页）和点赞榜（双字段游标）切换。
export function Explore() {
  const session = useSession()
  const [tab, setTab] = useState<Tab>('latest')

  return (
    <>
      <header className="bar space-y-2">
        <div className="flex items-center justify-between">
          <h1>发现</h1>
          <div className="flex items-center gap-1">
            <Link
              to="/shorts"
              className="btn-quiet py-1 text-accent-ink"
            >
              刷视频
            </Link>
            {!session && (
              <Link to="/welcome" className="btn py-1 text-sm">
                登录
              </Link>
            )}
          </div>
        </div>
        <div
          role="tablist"
          aria-label="动态排序"
          className="flex gap-2"
        >
          {tabs.map((t) => {
            const active = tab === t.id
            return (
              <button
                key={t.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(t.id)}
                className={`rounded-full px-3 py-1 text-sm font-medium transition
                  ${
                    active
                      ? 'bg-ink text-paper'
                      : 'text-mute hover:bg-hover hover:text-ink'
                  }`}
              >
                {t.label}
              </button>
            )
          })}
        </div>
      </header>
      {tab === 'latest' && <LatestTab />}
      {tab === 'hot' && <HotTab />}
      {tab === 'likes' && <LikesTab />}
    </>
  )
}
