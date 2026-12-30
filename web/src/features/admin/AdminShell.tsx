import { useQueryClient } from '@tanstack/react-query'
import {
  Activity,
  ArrowLeft,
  Database,
  Gauge,
  LogOut,
  ShieldCheck,
  type LucideIcon,
} from 'lucide-react'
import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, NavLink, Outlet } from 'react-router'
import { Failed, Skeletons } from '../../components/ui/Notice'
import { Toasts } from '../../components/ui/Toasts'
import {
  ApiError,
  getSession,
  request,
  setSession,
  signOut,
  type Session,
} from '../../lib/api'
import { errorText, handleHint, passwordHint } from '../../lib/messages'
import { useAdminCookieSync, useAdminMe, type OpsTask } from './opsApi'

const adminNav: Array<{
  to: string
  label: string
  Icon: LucideIcon
  end?: boolean
}> = [
  { to: '/admin', label: '内容管理', Icon: ShieldCheck, end: true },
  { to: '/admin/monitoring', label: '系统监控', Icon: Activity },
  { to: '/admin/seed', label: 'Seed 造数', Icon: Database },
  { to: '/admin/bench', label: 'k6 压测', Icon: Gauge },
]

const taskStatus = {
  running: '运行中',
  succeeded: '已完成',
  failed: '失败',
  cancelled: '已中止',
} satisfies Record<OpsTask['status'], string>

export function TaskLogPanel({
  task,
  heading,
  placeholder,
}: {
  task: OpsTask
  heading: string
  placeholder: string
}) {
  return (
    <section className="overflow-hidden rounded-2xl border border-line">
      <div className="flex items-center justify-between border-b border-line px-4 py-2.5 text-sm">
        <span className="font-medium">
          {heading}：{task.title}（{taskStatus[task.status]}）
        </span>
        {task.error && (
          <span className="text-xs text-red-700 dark:text-red-300">
            {task.error}
          </span>
        )}
      </div>
      <pre className="max-h-80 overflow-auto bg-hover/50 p-4 font-mono text-xs leading-relaxed">
        {task.logs && task.logs.length > 0
          ? task.logs.join('\n')
          : placeholder}
      </pre>
    </section>
  )
}

export function AdminLogin({
  currentHandle,
}: {
  currentHandle?: string
}) {
  const client = useQueryClient()
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (busy) return
    const form = new FormData(e.currentTarget)
    const handle = String(form.get('handle')).trim()
    // 密码保留原样，只在本次请求中使用。
    const password = String(form.get('password'))
    if (
      !password.trim() ||
      new TextEncoder().encode(password).length > 72
    ) {
      setProblem(passwordHint)
      return
    }
    setBusy(true)
    setProblem('')
    const previous = getSession()
    try {
      const account = await request<Session>(
        '/admin/login',
        {
          method: 'POST',
          json: { handle, password },
        },
        0,
      )
      setSession({
        handle: account.handle,
        token: account.token,
        expires_at: account.expires_at,
        refresh_token: account.refresh_token,
        refresh_expires_at: account.refresh_expires_at,
      })
      if (
        previous?.refresh_token &&
        previous.refresh_token !== account.refresh_token
      ) {
        void fetch('/api/logout', {
          // 只撤销旧账号的刷新令牌，忽略响应中清除新管理员 Cookie 的指令。
          credentials: 'omit',
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            refresh_token: previous.refresh_token,
          }),
          keepalive: true,
        }).catch(() => undefined)
      }
      await Promise.all([
        client.invalidateQueries({ queryKey: ['me'] }),
        client.invalidateQueries({ queryKey: ['admin'] }),
      ])
    } catch (error) {
      if (error instanceof ApiError && error.status === 403) {
        setProblem('该账号不是管理员，无法登录管理后台。')
      } else {
        setProblem(errorText(error, '连接失败，请检查网络后重试。'))
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="mx-auto max-w-sm px-6 py-12">
      {currentHandle && (
        <div className="mb-6 space-y-2 rounded-2xl border border-line p-4 text-sm">
          <p className="font-medium">此页面仅限管理员访问</p>
          <p className="text-mute">
            当前登录账号 @{currentHandle}{' '}
            不是管理员，请使用管理员账号登录。
          </p>
          <button
            type="button"
            className="btn-quiet px-0 text-accent-ink hover:bg-transparent hover:underline"
            onClick={() => void signOut()}
          >
            退出当前账号
          </button>
        </div>
      )}
      <form onSubmit={submit} className="space-y-5">
        <div>
          <h2 className="text-xl font-semibold tracking-tight">
            管理员登录
          </h2>
          <p className="mt-1 text-sm text-mute">
            仅限管理员账号登录，普通用户无法通过此入口登录。
          </p>
        </div>
        <label className="block text-sm">
          用户名
          <input
            className="field mt-1"
            name="handle"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            placeholder="输入管理员用户名"
            required
            pattern="[a-z0-9_]{3,20}"
            title={handleHint}
          />
        </label>
        <label className="block text-sm">
          密码
          <input
            className="field mt-1"
            name="password"
            placeholder="输入密码"
            type="password"
            autoComplete="current-password"
            required
          />
        </label>
        {problem && (
          <p
            role="alert"
            className="text-sm text-accent-ink first-letter:uppercase"
          >
            {problem}
          </p>
        )}
        <button className="btn w-full" disabled={busy}>
          {busy ? '请稍候…' : '登录管理后台'}
        </button>
        <p className="text-center text-sm text-mute">
          <Link to="/" className="hover:text-ink hover:underline">
            返回首页
          </Link>
        </p>
      </form>
    </section>
  )
}

export function AdminGate({ children }: { children: ReactNode }) {
  const { session, me, isAdmin } = useAdminMe()
  useAdminCookieSync(isAdmin)

  if (!session) return <AdminLogin />
  if (me.isPending) return <Skeletons />
  if (me.isError) return <Failed error={me.error} retry={me.refetch} />
  if (!me.data?.is_admin) {
    return <AdminLogin currentHandle={session.handle} />
  }
  return <>{children}</>
}

export function AdminShell() {
  const { session, isAdmin } = useAdminMe()

  return (
    <div className="min-h-dvh bg-paper text-ink">
      <header className="sticky top-0 z-20 border-b border-line bg-paper/90 backdrop-blur">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-3 px-4 py-3 sm:px-6">
          <div className="flex items-center gap-2 font-semibold">
            <ShieldCheck aria-hidden size={20} />
            <span>WispFeed 管理与运维台</span>
          </div>
          {isAdmin && (
            <nav
              aria-label="管理后台导航"
              className="flex flex-wrap items-center gap-1 sm:ml-4"
            >
              {adminNav.map(({ to, label, Icon, end }) => (
                <NavLink
                  key={to}
                  to={to}
                  end={end}
                  className={({ isActive }) =>
                    'inline-flex items-center gap-1.5 rounded-full px-3 py-1.5 text-sm font-medium transition ' +
                    (isActive
                      ? 'bg-ink text-paper'
                      : 'text-mute hover:bg-hover hover:text-ink')
                  }
                >
                  <Icon size={15} aria-hidden />
                  {label}
                </NavLink>
              ))}
            </nav>
          )}
          <div className="ml-auto flex items-center gap-2 text-sm">
            {isAdmin && session && (
              <span className="hidden text-xs text-mute md:inline">
                管理员 @{session.handle}
              </span>
            )}
            <Link
              to="/"
              className="btn-quiet inline-flex items-center gap-1.5"
            >
              <ArrowLeft size={15} aria-hidden />
              返回社区
            </Link>
            {isAdmin && (
              <button
                type="button"
                className="btn-quiet inline-flex items-center gap-1.5"
                onClick={() => void signOut()}
              >
                <LogOut size={15} aria-hidden />
                退出
              </button>
            )}
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-6xl">
        <AdminGate>
          <Outlet />
        </AdminGate>
      </main>
      <Toasts />
    </div>
  )
}
