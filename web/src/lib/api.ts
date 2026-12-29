import {
  clearSession,
  ensureFreshToken,
  getSession,
  refreshSession,
  rejectSession,
  setSession,
  signOut,
  signOutAll,
  subscribeSession,
  tokenExpiresSoon,
  useSession,
  type Session,
} from './session'
import { apiMessage, DisplayError } from './messages'
import { toast } from './toast'

export {
  clearSession,
  ensureFreshToken,
  getSession,
  refreshSession,
  rejectSession,
  setSession,
  signOut,
  signOutAll,
  subscribeSession,
  useSession,
  type Session,
}

// 接口响应的数据类型
export type Me = {
  is_admin?: boolean
  id: number
  handle: string
  bio?: string
  avatar_url?: string
}
export type Attachment = {
  media_id: number
  media_type: 'image' | 'video'
  position: number
  size_bytes: number
  url: string
  cover_url?: string
}
export type Post = {
  id: number
  handle: string
  avatar_url?: string
  body: string
  media: Attachment[]
  created_at: string
  likes: number
  liked: boolean
  comments?: number
  hot_score?: number
}
export type Page = { posts: Post[]; next_cursor: number | null }
export type LikesCursor = { likes: number; id: number }
export type LikesPage = {
  posts: Post[]
  next_cursor: LikesCursor | null
}
export type HotPage = {
  posts: Post[]
  as_of: number
  next_offset: number | null
  next_cursor?: LikesCursor | null
  has_more: boolean
  source: 'window' | 'fallback'
}
export type CommentItem = {
  id: number
  post_id: number
  root_id?: number
  parent_id?: number
  reply_to?: string
  handle: string
  avatar_url?: string
  body: string
  reply_count: number
  can_delete: boolean
  created_at: string
}
export type CommentPage = {
  comments: CommentItem[]
  next_cursor: number | null
}
export type UnreadCount = {
  unread: number
  capped?: boolean
  display?: string
}
export type Profile = {
  id: number
  handle: string
  bio?: string
  avatar_url?: string
  joined: string
  followers: number
  following: number
  posts: number
  followed_by_me: boolean
}
export type Suggestion = {
  handle: string
  avatar_url?: string
  followers: number
}
export type SocialUser = {
  id: number
  handle: string
  bio?: string
  avatar_url?: string
  followers: number
  followed_by_me: boolean
}
export type SocialPage = {
  users: SocialUser[]
  next_cursor: number | null
}
export type Note = {
  id: number
  kind: 'like' | 'comment' | 'reply' | 'follow' | 'mention'
  actor: string
  actor_count?: number
  recent_actors?: string[]
  post_id?: number
  comment_id?: number
  comment_body?: string
  created_at: string
  read_at?: string
  unread: boolean
  body: string // 被互动帖子的正文（关注通知为空）
}
export type Notes = {
  notifications: Note[]
  next_cursor: number | null
}

export class ApiError extends DisplayError {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

export const sleep = (ms: number) =>
  new Promise((resolve) => setTimeout(resolve, ms))

function isPublicAuthPost(path: string, method?: string) {
  const m = (method ?? 'GET').toUpperCase()
  return (
    m === 'POST' &&
    (path === '/login' ||
      path === '/admin/login' ||
      path === '/users' ||
      path === '/refresh' ||
      path === '/logout')
  )
}

// 同一请求可跨令牌轮换，但不能把前一个账号的操作交给新账号。
export function assertAccount(expected: Session | null) {
  if (getSession()?.handle !== expected?.handle) {
    throw new ApiError(401, '账号已切换，请重试。')
  }
}

// 同源请求自动携带有效令牌；遇到 401 时自动刷新会话并重试一次，错误统一转为 ApiError。
export async function request<T>(
  path: string,
  { json, ...init }: RequestInit & { json?: unknown } = {},
  waits = 2,
  refreshed = false,
): Promise<T> {
  const headers = new Headers(init.headers)
  const skipAuth = isPublicAuthPost(path, init.method)
  const current = skipAuth ? null : getSession()
  const token = !current
    ? null
    : !tokenExpiresSoon(current.expires_at)
      ? current.token
      : await ensureFreshToken()
  function checkAccount() {
    if (!skipAuth) assertAccount(current)
  }
  checkAccount()
  if (token) headers.set('Authorization', `Bearer ${token}`)
  const body = json !== undefined ? JSON.stringify(json) : init.body
  if (json !== undefined) {
    headers.set('Content-Type', 'application/json')
  }
  const res = await fetch(`/api${path}`, { ...init, headers, body })
  checkAccount()
  if (res.status === 401 && !skipAuth) {
    if (token && !refreshed) {
      const next = await refreshSession(token)
      checkAccount()
      if (next?.token) {
        return request(path, { json, ...init }, waits, true)
      }
    }
    if (token && refreshed) rejectSession(token)
  }
  if (res.status === 429 && waits > 0) {
    // 配额用尽时按服务端建议等待，最多自动重试两次
    const wait = Number(res.headers.get('Retry-After')) || 1
    toast(`请求过于频繁，${wait} 秒后自动重试。`)
    await sleep(wait * 1000)
    checkAccount()
    return request(path, { json, ...init }, waits - 1, refreshed)
  }
  if (!res.ok) {
    const data = await res.json().catch(() => null)
    throw new ApiError(res.status, apiMessage(res.status, data?.error))
  }
  return res.status === 204 ? (undefined as T) : res.json()
}
