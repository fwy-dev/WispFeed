import {
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { RefreshCw, ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import { ApiError, request, useSession, type Post } from '../../lib/api'
import { errorText } from '../../lib/messages'
import { toast } from '../../lib/toast'
import { PostMedia } from '../feed/PostMedia'
import { AdminGate } from './AdminShell'

const tabs = { posts: '动态', comments: '评论与回复', users: '用户' }
type Tab = keyof typeof tabs
type User = {
  id: number
  handle: string
  created_at: string
  status: 'active' | 'banned'
  is_admin: boolean
}
type Comment = {
  id: number
  handle: string
  created_at: string
  body: string
  post_id: number
  root_id?: number
}
type Item = User | Comment | Post
type Page = { next_cursor: number | null; items: Item[] }

async function loadPage(
  tab: Tab,
  search: string,
  cursor: number,
  signal: AbortSignal,
): Promise<Page> {
  const params = new URLSearchParams({ limit: '10' })
  if (cursor) params.set('cursor', String(cursor))
  if (search) params.set('handle', search)
  const page = await request<
    { next_cursor: number | null } & Partial<Record<Tab, Item[]>>
  >(`/admin/${tab}?${params}`, { signal })
  const items = page[tab]
  if (!Array.isArray(items)) throw new Error('管理列表格式错误')
  return { next_cursor: page.next_cursor, items }
}

function actionFor(item: Item) {
  const who = '@' + item.handle
  if ('status' in item) {
    if (item.is_admin) return null
    const banned = item.status === 'banned'
    return {
      label: banned ? '解封' : '封禁',
      destructive: !banned,
      method: banned ? 'DELETE' : 'PUT',
      path: `/admin/users/${item.id}/ban`,
      confirm: banned
        ? `确认解封 ${who}？该用户可重新登录。`
        : `确认封禁 ${who}？将禁止登录和新的写入，已发布内容会保留。`,
    }
  }
  const comment = 'post_id' in item
  const type = comment ? (item.root_id ? '回复' : '评论') : '动态'
  const extra = comment
    ? item.root_id
      ? ''
      : '其下所有回复也将删除。'
    : '关联评论、回复和附件也将删除。'
  return {
    label: '删除' + type,
    destructive: true,
    method: 'DELETE',
    path: `/admin/${comment ? 'comments' : 'posts'}/${item.id}`,
    confirm: `确认删除 ${who} 的${type} #${item.id}？${extra}此操作无法撤销。`,
  }
}

type Action = NonNullable<ReturnType<typeof actionFor>>

function Entry({
  item,
  busy,
  run,
}: {
  item: Item
  busy: boolean
  run: (action: Action) => void
}) {
  const action = actionFor(item)
  return (
    <li className="space-y-3 px-4 py-4">
      <div className="flex flex-wrap items-center gap-2">
        <Link
          className="text-sm font-semibold hover:underline"
          to={'/u/' + item.handle}
        >
          @{item.handle}
        </Link>
        <span className="text-xs text-mute">#{item.id}</span>
        {'status' in item && (
          <span
            className={
              'rounded-full bg-hover px-2 py-1 text-xs ' +
              (item.status === 'banned'
                ? 'text-red-700 dark:text-red-300'
                : 'text-mute')
            }
          >
            {item.is_admin
              ? '管理员'
              : item.status === 'banned'
                ? '已封禁'
                : '正常'}
          </span>
        )}
        {'post_id' in item && (
          <span className="text-xs text-mute">
            动态 #{item.post_id}
            {item.root_id
              ? ' · 回复评论 #' + item.root_id
              : ' · 一级评论'}
          </span>
        )}
        {action && (
          <button
            className={
              'btn-quiet ml-auto shrink-0 disabled:opacity-50 ' +
              (action.destructive
                ? 'text-red-700 dark:text-red-300'
                : '')
            }
            disabled={busy}
            onClick={() => {
              if (window.confirm(action.confirm)) run(action)
            }}
          >
            {action.label}
          </button>
        )}
      </div>
      {'body' in item && item.body && (
        <p className="whitespace-pre-wrap wrap-anywhere">{item.body}</p>
      )}
      {'media' in item && item.media.length > 0 && (
        <PostMedia media={item.media} handle={item.handle} />
      )}
      <p className="text-xs text-mute">
        {'status' in item ? '注册于 ' : ''}
        <time dateTime={item.created_at}>
          {new Date(item.created_at).toLocaleString('zh-CN')}
        </time>
      </p>
    </li>
  )
}

function Listing({ tab }: { tab: Tab }) {
  const client = useQueryClient()
  const session = useSession()
  const [input, setInput] = useState('')
  const [search, setSearch] = useState('')
  const [cursors, setCursors] = useState([0])
  const cursor = cursors.at(-1)!
  const query = useQuery({
    queryKey: ['admin', session?.handle, tab, search, cursor],
    queryFn: ({ signal }) => loadPage(tab, search, cursor, signal),
    retry: false,
    staleTime: 0,
    gcTime: 0,
  })
  const change = useMutation({
    mutationFn: ({ method, path }: Action) =>
      request<void>(path, { method }, 0),
    onSuccess: async (_, action) => {
      toast(action.label + '成功')
      await Promise.all(
        [
          'admin',
          'posts',
          'comments',
          'replies',
          'user',
          'suggestions',
          'notifications',
          'unread',
        ].map((key) => client.invalidateQueries({ queryKey: [key] })),
      )
    },
    onError: (err) => {
      toast(errorText(err, '操作失败，请稍后重试。'))
      if (err instanceof ApiError && err.status === 403) {
        void client.invalidateQueries({ queryKey: ['me'] })
      }
      if (err instanceof ApiError && [403, 404].includes(err.status))
        void query.refetch()
    },
  })
  const busy = change.isPending || query.isFetching
  const next = query.data?.next_cursor
  if (query.error instanceof ApiError && query.error.status === 403)
    return (
      <Notice title="此页面仅限管理员访问">
        <Link to="/" className="text-accent-ink">
          返回首页
        </Link>
      </Notice>
    )
  return (
    <>
      <div className="flex items-center gap-2 border-b border-line px-4 py-3">
        {tab === 'users' ? (
          <form
            className="flex min-w-0 flex-1 gap-2"
            onSubmit={(e) => {
              e.preventDefault()
              setSearch(input.trim().replace(/^@/, ''))
              setCursors([0])
            }}
          >
            <input
              className="field min-w-0 text-sm"
              type="search"
              aria-label="用户名"
              placeholder="输入完整用户名"
              value={input}
              onChange={(e) => setInput(e.target.value)}
            />
            <button className="btn shrink-0" disabled={busy}>
              查找
            </button>
            {search && (
              <button
                className="btn-quiet shrink-0"
                type="button"
                onClick={() => {
                  setInput('')
                  setSearch('')
                  setCursors([0])
                }}
              >
                全部
              </button>
            )}
          </form>
        ) : (
          <p className="text-sm text-mute">按发布时间从新到旧排列</p>
        )}
        <button
          className="ml-auto rounded-full p-2 hover:bg-hover"
          aria-label="刷新列表"
          disabled={busy}
          onClick={() => void query.refetch()}
        >
          <RefreshCw
            size={16}
            className={
              query.isFetching ? 'motion-safe:animate-spin' : ''
            }
          />
        </button>
      </div>
      {query.isPending ? (
        <Skeletons />
      ) : query.isError ? (
        <Failed error={query.error} retry={query.refetch} />
      ) : query.data.items.length === 0 ? (
        <Notice title={search ? '未找到该用户' : '本页暂无记录'} />
      ) : (
        <ul className="divide-y divide-line">
          {query.data.items.map((item) => (
            <Entry
              key={item.id}
              item={item}
              busy={busy}
              run={change.mutate}
            />
          ))}
        </ul>
      )}
      {(cursor > 0 || next) && (
        <div className="flex items-center justify-between border-t border-line p-4">
          <button
            className="btn-quiet disabled:opacity-40"
            disabled={busy || !cursor}
            onClick={() => setCursors(cursors.slice(0, -1))}
          >
            上一页
          </button>
          <span className="text-sm text-mute">
            第 {cursors.length} 页
          </span>
          <button
            className="btn-quiet disabled:opacity-40"
            disabled={busy || !next}
            onClick={() => next && setCursors([...cursors, next])}
          >
            下一页
          </button>
        </div>
      )}
    </>
  )
}

export function AdminContent() {
  const session = useSession()
  const [tab, setTab] = useState<Tab>('posts')

  return (
    <div className="mx-auto max-w-3xl border-x border-line">
      <header className="bar">
        <h1 className="flex items-center gap-2">
          <ShieldCheck aria-hidden size={20} />
          内容与用户管理
        </h1>
        <div className="mt-3 flex gap-1">
          {(Object.keys(tabs) as Tab[]).map((key) => (
            <button
              key={key}
              aria-pressed={tab === key}
              className="rounded-full px-3 py-1.5 text-sm font-medium text-mute aria-pressed:bg-ink aria-pressed:text-paper"
              onClick={() => setTab(key)}
            >
              {tabs[key]}
            </button>
          ))}
        </div>
      </header>
      <Listing tab={tab} key={`${session?.handle}:${tab}`} />
    </div>
  )
}

export function Admin() {
  return (
    <AdminGate>
      <AdminContent />
    </AdminGate>
  )
}
