import { useQuery } from '@tanstack/react-query'
import { ShieldCheck } from 'lucide-react'
import { Link } from 'react-router'
import { request, useSession, type Me } from '../../lib/api'

export function AdminLink() {
  const session = useSession()
  const me = useQuery({
    queryKey: ['me', session?.handle],
    queryFn: ({ signal }) => request<Me>('/me', { signal }),
    enabled: !!session,
    retry: false,
    staleTime: 0,
  })
  if (!me.data?.is_admin) return null
  return (
    <Link
      className="mt-4 inline-flex items-center gap-2 text-sm font-medium text-accent-ink hover:underline"
      to="/admin"
    >
      <ShieldCheck size={17} aria-hidden /> 管理后台
    </Link>
  )
}
