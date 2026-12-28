import { queryOptions } from '@tanstack/react-query'
import { request, type Profile } from '../../lib/api'

// 个人主页和私信查找共用资料缓存，关注状态变化时由 FollowButton 统一刷新。
export const profileOptions = (handle: string) =>
  queryOptions({
    queryKey: ['user', handle],
    queryFn: ({ signal }) =>
      request<Profile>(`/users/${encodeURIComponent(handle)}`, {
        signal,
      }),
  })
