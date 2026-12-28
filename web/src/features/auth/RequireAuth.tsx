import type { ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router'
import { useSession } from '../../lib/api'

// 私有页面路由守卫：未登录时记录目标地址并跳转欢迎页。
export function RequireAuth({ children }: { children: ReactNode }) {
  const session = useSession()
  const location = useLocation()
  if (!session) {
    const next = encodeURIComponent(location.pathname + location.search)
    return <Navigate to={`/welcome?next=${next}`} replace />
  }
  return children
}
