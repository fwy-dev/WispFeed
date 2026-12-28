import { useSyncExternalStore } from 'react'

// 本地保存访问令牌、刷新令牌和用户名，支持多标签页同步。
export type Session = {
  handle: string
  token: string
  expires_at: string
  refresh_token: string
  refresh_expires_at: string
}

const storageKey = 'feed.session'
const refreshLeadMs = 60_000

const listeners = new Set<() => void>()
let cachedRaw: string | null | undefined
let cachedSession: Session | null = null
const inFlight = new Map<string, Promise<Session | null>>()

function notify() {
  for (const listener of listeners) listener()
}

function isValidSession(value: unknown): value is Session {
  if (!value || typeof value !== 'object') return false
  const s = value as Partial<Session>
  return Boolean(
    typeof s.handle === 'string' &&
    s.handle &&
    typeof s.token === 'string' &&
    s.token &&
    typeof s.expires_at === 'string' &&
    s.expires_at &&
    typeof s.refresh_token === 'string' &&
    s.refresh_token &&
    typeof s.refresh_expires_at === 'string' &&
    s.refresh_expires_at,
  )
}

export function getSession(): Session | null {
  const raw = localStorage.getItem(storageKey)
  if (raw === cachedRaw) return cachedSession
  if (!raw) {
    cachedRaw = null
    cachedSession = null
    return null
  }
  try {
    const parsed: unknown = JSON.parse(raw)
    if (isValidSession(parsed)) {
      cachedRaw = raw
      cachedSession = parsed
      return cachedSession
    }
  } catch {
    // 损坏或旧版会话直接清理，避免继续携带无效凭据。
  }
  localStorage.removeItem(storageKey)
  cachedRaw = null
  cachedSession = null
  return null
}

export function setSession(session: Session) {
  const raw = JSON.stringify(session)
  localStorage.setItem(storageKey, raw)
  cachedRaw = raw
  cachedSession = session
  notify()
}

export function clearSession() {
  const had =
    getSession() !== null || localStorage.getItem(storageKey) !== null
  localStorage.removeItem(storageKey)
  cachedRaw = null
  cachedSession = null
  if (had) notify()
}

export function subscribeSession(listener: () => void) {
  listeners.add(listener)
  const onStorage = (event: StorageEvent) => {
    if (event.key === null || event.key === storageKey) {
      cachedRaw = undefined
      notify()
    }
  }
  window.addEventListener('storage', onStorage)
  return () => {
    listeners.delete(listener)
    window.removeEventListener('storage', onStorage)
  }
}

export function useSession(): Session | null {
  return useSyncExternalStore(subscribeSession, getSession, () => null)
}

// 延迟返回的旧 401 不能清掉刚轮换或重新建立的新会话。
export function rejectSession(token?: string) {
  if (token && getSession()?.token === token) clearSession()
}

export function tokenExpiresSoon(iso: string, leadMs = refreshLeadMs) {
  const at = Date.parse(iso)
  return Number.isNaN(at) || at - Date.now() <= leadMs
}

// 并发请求共用一次 /refresh，防止同一 refresh_token 被重复提交而触发轮换冲突。
export function refreshSession(
  failedToken?: string,
): Promise<Session | null> {
  const current = getSession()
  if (!current) return Promise.resolve(null)
  if (failedToken && current.token !== failedToken) {
    return Promise.resolve(current)
  }
  const key = current.refresh_token
  const pending = inFlight.get(key)
  if (pending) return pending
  if (tokenExpiresSoon(current.refresh_expires_at, 0)) {
    clearSession()
    return Promise.resolve(null)
  }

  const result = (async () => {
    try {
      const res = await fetch('/api/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: key }),
      })
      if (res.ok) {
        const data: unknown = await res.json().catch(() => null)
        if (isValidSession(data)) {
          const next: Session = {
            handle: data.handle,
            token: data.token,
            expires_at: data.expires_at,
            refresh_token: data.refresh_token,
            refresh_expires_at: data.refresh_expires_at,
          }
          // 请求期间可能已注销、改密或切换账号，旧响应无权恢复原会话。
          if (getSession()?.refresh_token !== key) return null
          setSession(next)
          return next
        }
        return null
      }
      if (res.status === 401 || res.status === 403) {
        if (getSession()?.refresh_token === key) {
          clearSession()
        }
      }
      return null
    } catch {
      return null
    }
  })().finally(() => inFlight.delete(key))
  inFlight.set(key, result)
  return result
}

// 临近过期时先尝试自动续期；网络抖动且原令牌尚未过期时继续沿用原令牌。
export async function ensureFreshToken(): Promise<string | null> {
  const current = getSession()
  if (!current) return null
  if (!tokenExpiresSoon(current.expires_at)) return current.token
  const refreshed = await refreshSession(current.token)
  if (refreshed) return refreshed.token
  const remaining = getSession()
  if (
    remaining?.handle === current.handle &&
    !tokenExpiresSoon(remaining.expires_at, 0)
  ) {
    return remaining.token
  }
  return null
}

// 单端退出先清除本地会话，随后请求撤销当前刷新令牌。
export async function signOut() {
  const current = getSession()
  clearSession()
  if (!current?.refresh_token) return
  try {
    await fetch('/api/logout', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ refresh_token: current.refresh_token }),
      keepalive: true,
    })
  } catch {
    // 即使网络失败也已完成本地退出。
  }
}

// 本机立即退出。只有服务端确认成功，才可以告诉用户其他设备的续期已撤销。
export async function signOutAll() {
  const current = getSession()
  if (!current) return
  const token = (await ensureFreshToken()) ?? current.token
  if (getSession()?.handle !== current.handle) return
  clearSession()
  if (!token) return false
  try {
    const result = await fetch('/api/logout/all', {
      method: 'POST',
      headers: { Authorization: `Bearer ${token}` },
      keepalive: true,
    })
    return result.ok
  } catch {
    return false
  }
}
