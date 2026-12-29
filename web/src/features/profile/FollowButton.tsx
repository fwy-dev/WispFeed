import { useMutation } from '@tanstack/react-query'
import { useLocation, useNavigate } from 'react-router'
import { request, useSession } from '../../lib/api'

type Props = { handle: string; following: boolean }

// 先显示用户希望的关注状态，响应后刷新计数和首页；游客点击时引导登录。
export function FollowButton({ handle, following }: Props) {
  const session = useSession()
  const navigate = useNavigate()
  const location = useLocation()
  const follow = useMutation({
    mutationFn: (on: boolean) =>
      request(`/users/${handle}/follow`, {
        method: on ? 'POST' : 'DELETE',
      }),
    onSettled: (_data, _error, _on, _result, { client }) =>
      Promise.all([
        client.invalidateQueries({ queryKey: ['user', handle] }),
        client.invalidateQueries({
          queryKey: ['user', session?.handle],
        }),
        client.invalidateQueries({ queryKey: ['social'] }),
        client.invalidateQueries({ queryKey: ['messages', 'thread'] }),
        client.invalidateQueries({ queryKey: ['messages', 'inbox'] }),
        client.invalidateQueries({ queryKey: ['suggestions'] }),
        client.invalidateQueries({ queryKey: ['posts', 'home'] }),
      ]),
  })
  const on = follow.isPending ? follow.variables : following
  return (
    <button
      disabled={follow.isPending}
      onClick={() => {
        if (!session) {
          navigate(
            `/welcome?next=${encodeURIComponent(location.pathname)}`,
          )
          return
        }
        follow.mutate(!on)
      }}
      className={
        on
          ? 'btn-quiet shrink-0 text-mute'
          : 'btn-quiet shrink-0 border-mute'
      }
    >
      {on ? '已关注' : '关注'}
    </button>
  )
}
