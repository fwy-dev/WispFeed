import { useState, type FormEvent } from 'react'
import {
  Link,
  Navigate,
  useNavigate,
  useSearchParams,
} from 'react-router'
import {
  request,
  setSession,
  useSession,
  type Session,
} from '../../lib/api'
import { errorText, handleHint, passwordHint } from '../../lib/messages'

function safeNext(raw: string | null) {
  if (!raw || !raw.startsWith('/') || raw.startsWith('//')) return '/'
  return raw
}

function isAdminPath(path: string) {
  return (
    path === '/admin' ||
    path.startsWith('/admin?') ||
    path.startsWith('/admin/')
  )
}

export function Welcome() {
  const session = useSession()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const target = safeNext(params.get('next'))
  const [register, setRegister] = useState(
    params.get('mode') === 'register',
  )
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')

  if (session) {
    return <Navigate to={target} replace />
  }
  if (isAdminPath(target)) {
    return <Navigate to={target} replace />
  }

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
    try {
      const account = await request<Session>(
        register ? '/users' : '/login',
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
      navigate(target, { replace: true })
    } catch (error) {
      setProblem(errorText(error, '连接失败，请检查网络后重试。'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <main
      className="mx-auto grid min-h-dvh max-w-4xl content-center
        items-center gap-12 px-6 py-16 lg:grid-cols-2 lg:gap-20"
    >
      <header>
        <p className="text-4xl font-semibold tracking-tight sm:text-5xl lg:text-6xl">
          <img
            src="/favicon.svg?v=2"
            alt=""
            className="mr-2 inline-block size-[1em] align-[-0.12em]"
          />
          WispFeed
        </p>
        <p className="mt-4 max-w-xs text-lg text-mute">
          看看关注的人在分享什么，也发一条自己的动态吧。
        </p>
      </header>

      <form onSubmit={submit} className="space-y-5">
        <h1 className="text-2xl font-semibold tracking-tight">
          {register ? '注册账号' : '登录账号'}
        </h1>
        <label className="block text-sm">
          用户名
          <input
            className="field mt-1"
            name="handle"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            placeholder="输入用户名"
            required
            pattern="[a-z0-9_]{3,20}"
            title={handleHint}
          />
        </label>
        {register && (
          <p className="-mt-3 text-sm text-mute">{handleHint}</p>
        )}
        <label className="block text-sm">
          密码
          <input
            key={register ? 'new' : 'current'}
            className="field mt-1"
            name="password"
            placeholder="输入密码"
            type="password"
            autoComplete={
              register ? 'new-password' : 'current-password'
            }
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
          {busy ? '请稍候…' : register ? '注册' : '登录'}
        </button>
        <p className="text-center text-sm text-mute">
          {register ? '已有账号？' : '还没有账号？'}{' '}
          <button
            type="button"
            disabled={busy}
            className="font-medium text-accent-ink hover:underline"
            onClick={() => {
              setRegister(!register)
              setProblem('')
            }}
          >
            {register ? '登录' : '注册'}
          </button>
        </p>
        <p className="text-center text-sm text-mute">
          <Link to="/" className="hover:text-ink hover:underline">
            先随便看看
          </Link>
        </p>
      </form>
    </main>
  )
}
