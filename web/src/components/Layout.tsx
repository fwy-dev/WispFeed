import { useQuery } from '@tanstack/react-query'
import {
  Bell,
  Compass,
  House,
  LogIn,
  Mail,
  User,
  type LucideIcon,
} from 'lucide-react'
import { Link, NavLink, Outlet } from 'react-router'
import { useLive } from '../features/live/useLive'
import {
  formatUnread,
  unreadOptions,
} from '../features/notifications/unread'
import { Suggestions } from '../features/profile/Suggestions'
import { request, useSession } from '../lib/api'
import { Settings } from './Settings'
import { Toasts } from './ui/Toasts'

const item = `relative flex items-center gap-4 rounded-full p-3
  text-mute hover:bg-hover hover:text-ink lg:px-4`

export function Layout() {
  const session = useSession()
  const live = useLive()
  const unread =
    useQuery({ ...unreadOptions, enabled: Boolean(session) }).data ?? 0

  const dm = useQuery({
    queryKey: ['messages', 'unread'],
    enabled: !!session,
    queryFn: ({ signal }) =>
      request<{ unread: number }>('/messages/unread', { signal }),
    refetchOnWindowFocus: true,
    refetchInterval: 30000,
    staleTime: 0,
  })
  const link = (to: string, Icon: LucideIcon, label: string, n = 0) => (
    <NavLink
      to={to}
      end={to !== '/messages'}
      className={({ isActive }) =>
        isActive ? `${item} bg-hover font-semibold text-ink!` : item
      }
    >
      <Icon size={22} aria-hidden />
      <span className="sr-only lg:not-sr-only">{label}</span>
      {n > 0 && (
        <span
          className="absolute top-1.5 left-7 rounded-full bg-accent px-1.5
            text-xs font-semibold text-on-accent tabular-nums"
        >
          {formatUnread(n)}
          <span className="sr-only"> 条未读{label}</span>
        </span>
      )}
    </NavLink>
  )

  return (
    <div
      className="mx-auto max-w-6xl sm:grid sm:grid-cols-[5rem_1fr]
        lg:grid-cols-[15rem_minmax(0,38rem)_1fr]"
    >
      <nav
        aria-label="主导航"
        className="fixed inset-x-0 bottom-0 z-20 flex justify-around
          border-t border-line bg-paper sm:sticky sm:top-0 sm:h-dvh
          sm:flex-col sm:justify-start sm:gap-1 sm:border-0 sm:p-3"
      >
        <p className="hidden px-4 py-3 text-xl font-semibold lg:block">
          <img
            src="/favicon.svg?v=2"
            alt=""
            className="mr-2 inline-block size-[1em] align-[-0.12em]"
          />
          WispFeed
        </p>
        {session ? (
          <>
            {link('/', House, '首页')}
            {link('/explore', Compass, '发现')}
            {link('/messages', Mail, '私信', dm.data?.unread ?? 0)}
            {link('/notifications', Bell, '通知', unread)}
            {link(`/u/${session.handle}`, User, '个人主页')}
          </>
        ) : (
          <>
            {link('/', House, '首页')}
            {link('/explore', Compass, '发现')}
            {link('/welcome', LogIn, '登录')}
          </>
        )}
        <Settings
          className="mt-auto hidden flex-col gap-1 sm:flex"
          button={item}
          label="sr-only lg:not-sr-only"
        />
      </nav>

      <main className="min-h-dvh min-w-0 pb-16 sm:border-x sm:border-line sm:pb-0">
        <Outlet />
      </main>

      <aside className="sticky top-0 hidden h-dvh space-y-8 p-6 lg:block">
        {!session && (
          <section className="space-y-3 rounded-2xl border border-line p-4">
            <h2 className="text-sm font-semibold">加入讨论</h2>
            <p className="text-sm text-mute">
              登录后即可发布动态、关注好友、点赞并接收实时通知。
            </p>
            <div className="flex gap-2">
              <Link
                to="/welcome"
                className="btn flex-1 text-center text-sm"
              >
                登录
              </Link>
              <Link
                to="/welcome?mode=register"
                className="btn-quiet flex-1 text-center text-sm"
              >
                注册
              </Link>
            </div>
          </section>
        )}
        <Suggestions />
        {session && (
          <p className="flex items-center gap-2 text-xs text-mute">
            <span
              className={`size-1.5 rounded-full
                ${live === 'live' ? 'bg-accent' : 'bg-line'}`}
            />
            {live === 'live' ? '实时通知已连接' : '正在连接…'}
          </p>
        )}
      </aside>
      <Toasts />
    </div>
  )
}
