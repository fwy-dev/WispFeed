import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { Notice } from '../../components/ui/Notice'
import { useSession } from '../../lib/api'
import { freshOptions } from '../live/useLive'
import { Suggestions } from '../profile/Suggestions'
import { Composer } from './Composer'
import { PostList } from './PostList'
import { postsOptions } from './posts'
import { Recommendation } from './Recommendation'

const feedOptions = postsOptions('/feed', 'home')

function FollowingHome() {
  const client = useQueryClient()
  const feed = useInfiniteQuery(feedOptions)
  const ids = useQuery(freshOptions).data ?? []
  const posts = feed.data?.pages.flatMap((p) => p.posts)
  const fresh = posts
    ? ids.filter((id) => !posts.some((p) => p.id === id)).length
    : 0
  function showFresh() {
    client.setQueryData(freshOptions.queryKey, [])
    client.resetQueries({ queryKey: feedOptions.queryKey })
    window.scrollTo({ top: 0 })
  }
  return (
    <>
      {fresh > 0 && (
        <div className="sticky top-[3.75rem] z-10 bg-paper p-2 text-center">
          <button
            onClick={showFresh}
            className="btn motion-safe:animate-drop"
          >
            查看 {fresh} 条新动态
          </button>
        </div>
      )}
      <PostList
        query={feed}
        empty={
          <Notice title="暂无关注动态">
            关注感兴趣的人，就能在这里看到他们的动态。
            <div className="mt-6 text-left">
              <Suggestions />
            </div>
          </Notice>
        }
      />
    </>
  )
}

export function Home() {
  const session = useSession()
  const [params, setParams] = useSearchParams()
  const following = params.get('tab') === 'following'
  function switchTab(next: boolean) {
    setParams(next ? { tab: 'following' } : {}, { replace: true })
    window.scrollTo({ top: 0 })
  }
  return (
    <>
      <header className="bar flex h-[3.75rem] items-center justify-between">
        <h1 className="sr-only">首页</h1>
        <div
          role="tablist"
          aria-label="首页动态"
          className="flex gap-2"
        >
          {['推荐', '关注'].map((tab, i) => (
            <button
              type="button"
              key={tab}
              role="tab"
              aria-selected={following === (i === 1)}
              onClick={() => switchTab(i === 1)}
              className="rounded-full px-4 py-1.5 text-sm font-medium text-mute transition aria-selected:bg-ink aria-selected:text-paper"
            >
              {tab}
            </button>
          ))}
        </div>
        {!session && (
          <Link className="btn py-1 text-sm" to="/welcome">
            登录
          </Link>
        )}
      </header>
      {session && <Composer key={`composer:${session.handle}`} />}
      {!following ? (
        <Recommendation key={session?.handle ?? ''} />
      ) : session ? (
        <FollowingHome />
      ) : (
        <Notice title="登录后查看关注动态">
          <Link
            className="text-accent-ink"
            to="/welcome?next=%2F%3Ftab%3Dfollowing"
          >
            去登录
          </Link>
        </Notice>
      )}
    </>
  )
}
