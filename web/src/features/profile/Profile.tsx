import {
  infiniteQueryOptions,
  useInfiniteQuery,
  useQuery,
} from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { AdminLink } from '../admin/AdminLink'
import { Settings } from '../../components/Settings'
import { Avatar } from '../../components/ui/Avatar'
import { More } from '../../components/ui/More'
import {
  Failed,
  Notice,
  NotFound,
  Skeletons,
} from '../../components/ui/Notice'
import {
  ApiError,
  request,
  useSession,
  type SocialPage,
} from '../../lib/api'
import { month } from '../../lib/time'
import { PostList } from '../feed/PostList'
import { postsOptions } from '../feed/posts'
import { EditProfile } from './EditProfile'
import { FollowButton } from './FollowButton'
import { profileOptions } from './profileOptions'

type ProfileTab = 'posts' | 'likes' | 'followers' | 'following'

const socialOptions = (
  handle: string,
  kind: 'followers' | 'following',
) =>
  infiniteQueryOptions({
    queryKey: ['social', handle, kind],
    queryFn: ({ pageParam }) =>
      request<SocialPage>(
        `/users/${handle}/${kind}?cursor=${pageParam || ''}`,
      ),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor,
  })

const myLikesOptions = postsOptions('/me/likes', 'my-likes')

function SocialList({
  handle,
  kind,
}: {
  handle: string
  kind: 'followers' | 'following'
}) {
  const session = useSession()
  const query = useInfiniteQuery(socialOptions(handle, kind))
  if (query.isPending) return <Skeletons />
  if (query.isError) {
    return <Failed error={query.error} retry={query.refetch} />
  }
  const users = query.data.pages.flatMap((page) => page.users)
  if (!users.length) {
    return (
      <Notice
        title={kind === 'followers' ? '暂无粉丝' : '还没有关注任何人'}
      />
    )
  }
  return (
    <>
      <ul className="divide-y divide-line border-b border-line">
        {users.map((u) => (
          <li key={u.id} className="flex items-start gap-3 px-4 py-3.5">
            <Avatar handle={u.handle} src={u.avatar_url} />
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <Link
                  to={`/u/${u.handle}`}
                  className="truncate font-medium hover:underline"
                >
                  @{u.handle}
                </Link>
                <span className="text-xs text-mute tabular-nums">
                  {u.followers.toLocaleString('zh-CN')} 位粉丝
                </span>
              </div>
              {u.bio && (
                <p className="mt-1 line-clamp-2 text-sm text-mute wrap-anywhere">
                  {u.bio}
                </p>
              )}
            </div>
            {session?.handle !== u.handle && (
              <FollowButton
                handle={u.handle}
                following={u.followed_by_me}
              />
            )}
          </li>
        ))}
      </ul>
      <More pages={query} />
    </>
  )
}

function LikedPostsTab() {
  const query = useInfiniteQuery(myLikesOptions)
  return (
    <PostList
      query={query}
      empty={
        <Notice title="还没有赞过动态">
          你赞过的动态会保存在这里，方便随时回看。
        </Notice>
      }
    />
  )
}

export function Profile() {
  const { handle = '' } = useParams()
  const session = useSession()
  const mine = session?.handle === handle
  const [editing, setEditing] = useState(false)
  const [tabState, setTabState] = useState<{
    handle: string
    tab: ProfileTab
  }>({ handle, tab: 'posts' })
  const activeTab: ProfileTab =
    tabState.handle === handle && (tabState.tab !== 'likes' || mine)
      ? tabState.tab
      : 'posts'

  const setTab = (tab: ProfileTab) => setTabState({ handle, tab })

  const user = useQuery(profileOptions(handle))
  const posts = useInfiniteQuery(
    postsOptions(`/users/${handle}/posts`, `@${handle}`),
  )
  if (user.error instanceof ApiError && user.error.status === 404) {
    return <NotFound />
  }
  if (user.isError) {
    return <Failed error={user.error} retry={user.refetch} />
  }
  const p = user.data
  const counts: [number, string, ProfileTab][] | undefined = p && [
    [p.posts, '动态', 'posts'],
    [p.followers, '粉丝', 'followers'],
    [p.following, '关注', 'following'],
  ]

  const tabs: { id: ProfileTab; label: string }[] = [
    { id: 'posts', label: '动态' },
    ...(mine ? [{ id: 'likes' as const, label: '赞过' }] : []),
    { id: 'followers', label: '粉丝' },
    { id: 'following', label: '关注' },
  ]

  return (
    <>
      <h1 className="bar">个人主页</h1>
      <header className="border-b border-line px-4 pt-6 pb-3">
        <div className="flex items-center gap-4">
          <Avatar handle={handle} src={p?.avatar_url} size={64} />
          <div className="min-w-0 flex-1">
            <p className="truncate text-xl font-semibold">@{handle}</p>
            <p className="h-5 text-sm text-mute">
              {p && `${month(p.joined)}加入`}
            </p>
          </div>
          {p && mine && (
            <button
              type="button"
              onClick={() => setEditing((open) => !open)}
              className="btn-quiet text-sm"
            >
              {editing ? '关闭' : '编辑资料'}
            </button>
          )}
          {!!p?.id && !mine && (
            <Link
              className="btn-quiet shrink-0"
              to={`/messages/${p.id}`}
            >
              私信
            </Link>
          )}
          {p && !mine && (
            <FollowButton
              handle={handle}
              following={p.followed_by_me}
            />
          )}
        </div>
        {mine && <AdminLink />}
        {p?.bio && (
          <p className="mt-4 whitespace-pre-wrap wrap-anywhere text-sm">
            {p.bio}
          </p>
        )}
        <ul className="mt-5 flex flex-wrap gap-x-5 gap-y-1 text-sm text-mute">
          {counts?.map(([n, label, target]) => (
            <li key={label}>
              <button
                type="button"
                onClick={() => setTab(target)}
                className="hover:text-ink hover:underline"
              >
                <b className="font-semibold text-ink tabular-nums">
                  {n.toLocaleString('zh-CN')}
                </b>{' '}
                {label}
              </button>
            </li>
          ))}
        </ul>
        {p && mine && editing && (
          <EditProfile profile={p} onClose={() => setEditing(false)} />
        )}
        {mine && (
          <Settings
            className="mt-5 flex flex-wrap gap-2 sm:hidden"
            button="btn-quiet flex items-center gap-2"
          />
        )}
        <div
          role="tablist"
          aria-label="个人主页栏目"
          className="mt-4 flex flex-wrap gap-2"
        >
          {tabs.map((t) => {
            const active = activeTab === t.id
            return (
              <button
                key={t.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(t.id)}
                className={`rounded-full px-3 py-1 text-sm font-medium transition ${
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
      {activeTab === 'posts' && (
        <PostList query={posts} empty={<Notice title="暂无动态" />} />
      )}
      {activeTab === 'likes' && mine && <LikedPostsTab />}
      {activeTab === 'followers' && (
        <SocialList handle={handle} kind="followers" />
      )}
      {activeTab === 'following' && (
        <SocialList handle={handle} kind="following" />
      )}
    </>
  )
}
