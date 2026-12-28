import {
  infiniteQueryOptions,
  useMutation,
  type InfiniteData,
  type QueryClient,
} from '@tanstack/react-query'
import { request, type Page, type Post } from '../../lib/api'
import { record } from './history'
import { toast } from '../../lib/toast'

// 首页和个人主页分别缓存，按最后一条帖子 ID 翻页
export const postsOptions = (path: string, name: string) =>
  infiniteQueryOptions({
    queryKey: ['posts', name],
    queryFn: ({ pageParam }) =>
      request<Page>(`${path}?cursor=${pageParam || ''}`),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_cursor,
  })

export const latestOptions = postsOptions('/explore', 'explore-latest')
export const shortsOptions = postsOptions('/explore/videos', 'shorts')

// 更新所有已缓存列表中的同一帖子
export function updatePost(
  client: QueryClient,
  id: number,
  change: (post: Post) => Post,
) {
  client.setQueriesData<InfiniteData<Page>>(
    { queryKey: ['posts'] },
    (data) =>
      data && {
        ...data,
        pages: data.pages.map((page) => ({
          ...page,
          posts: page.posts.map((p) => (p.id === id ? change(p) : p)),
        })),
      },
  )
}

// 先更新界面再提交点赞。后台按秒汇总计数，立即刷新可能读到旧值
export function useLike() {
  return useMutation({
    mutationFn: (post: Post) =>
      request(`/posts/${post.id}/like`, {
        method: post.liked ? 'DELETE' : 'POST',
      }),
    onMutate: async (post, { client }) => {
      await client.cancelQueries({ queryKey: ['posts'] })
      updatePost(client, post.id, (p) => ({
        ...p,
        liked: !post.liked,
        likes: Math.max(0, p.likes + (post.liked ? -1 : 1)),
      }))
    },
    onSuccess: (_data, post, _result, { client }) => {
      if (!post.liked) record(post, 'deep')
      return client.invalidateQueries({
        queryKey: ['posts', 'my-likes'],
      })
    },
    onError: (_error, post, _result, { client }) => {
      updatePost(client, post.id, () => post)
      toast('点赞操作失败，请重试。')
    },
  })
}
