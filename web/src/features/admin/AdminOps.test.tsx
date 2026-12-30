import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import { clearSession, setSession } from '../../lib/api'
import { AdminContent } from './Admin'
import { AdminShell } from './AdminShell'
import { BenchPage } from './BenchPage'
import { MonitoringPage } from './MonitoringPage'
import { SeedPage } from './SeedPage'

afterEach(() => {
  cleanup()
  clearSession()
  localStorage.clear()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function mountAt(path: string, asAdmin = true, signedIn = true) {
  if (signedIn) {
    setSession({
      handle: asAdmin ? 'boss' : 'reader',
      token: asAdmin ? 'admin-jwt' : 'user-jwt',
      refresh_token: 'refresh',
      expires_at: '2099-01-01T00:00:00Z',
      refresh_expires_at: '2099-01-08T00:00:00Z',
    })
  }
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/admin" element={<AdminShell />}>
            <Route index element={<AdminContent />} />
            <Route path="monitoring" element={<MonitoringPage />} />
            <Route path="seed" element={<SeedPage />} />
            <Route path="bench" element={<BenchPage />} />
          </Route>
          <Route path="/" element={<p>首页</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

test('未登录和普通用户访问监控/造数/压测独立页面均被管理员守卫拦截', async () => {
  const calls: string[] = []
  vi.stubGlobal('fetch', async (path: string) => {
    calls.push(path)
    if (path === '/api/me') return Response.json({ handle: 'reader' })
    return new Response(null, { status: 403 })
  })

  mountAt('/admin/monitoring', false, false)
  await screen.findByText('管理员登录')
  expect(calls.some((p) => p.includes('/ops/'))).toBe(false)
  cleanup()

  mountAt('/admin/seed', false, true)
  await screen.findByText('此页面仅限管理员访问')
  expect(screen.queryByText('Seed 中文社区数据生成')).toBeNull()
  expect(calls.some((p) => p.includes('/ops/'))).toBe(false)
})

test('管理员访问 /admin/monitoring 同步鉴权 Cookie 并展示指标、告警与 Grafana 面板', async () => {
  let cookieSynced = false
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    if (path === '/api/me')
      return Response.json({ handle: 'boss', is_admin: true })
    if (
      path === '/api/admin/session-cookie' &&
      init?.method === 'POST'
    ) {
      cookieSynced = true
      return new Response(null, { status: 204 })
    }
    if (path === '/api/admin/ops/monitoring') {
      return Response.json({
        available: true,
        prometheus_configured: true,
        grafana_embed_url: '/grafana/d/feed/feed?orgId=1&kiosk=tv',
        grafana_full_url: '/grafana/d/feed/feed',
        scraped_at: '2026-12-29T10:00:00Z',
        targets: [
          {
            job: 'api',
            instance: 'api:9081',
            health: 'up',
            last_scrape: '2026-12-29T10:00:00Z',
          },
        ],
        alerts: [
          {
            name: 'FeedHighP99Latency',
            state: 'inactive',
            severity: 'warning',
            summary: '成功请求 P99 延迟过高',
            active_count: 0,
          },
        ],
        metrics: {
          qps: 42.5,
          success_rate_pct: 99.95,
          p95_ms: 8.2,
          p99_ms: 14.3,
          rate_limited_rps: 0,
          server_error_rps: 0,
          db_primary_in_use: 3,
          db_primary_max: 25,
          db_replica_in_use: 2,
          db_replica_max: 25,
          timeline_hit_pct: 94.2,
          jobs_waiting: 0,
          jobs_dead: 0,
          live_streams: 12,
        },
      })
    }
    return new Response(null, { status: 404 })
  })

  mountAt('/admin/monitoring')
  await screen.findByText('42.5 req/s')
  await screen.findByText('成功请求 P99 延迟过高')
  const frame = await screen.findByTitle('Grafana 监控大屏')
  expect(frame.getAttribute('src')).toContain('/grafana/d/feed/feed')
  await waitFor(() => expect(cookieSynced).toBe(true))
})

test('管理员在 /admin/seed 可预估资源并输入库名确认后触发造数', async () => {
  const posts: Array<{ path: string; body: unknown }> = []
  let taskRunning = false
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    if (path === '/api/me')
      return Response.json({ handle: 'boss', is_admin: true })
    if (path === '/api/admin/session-cookie')
      return new Response(null, { status: 204 })
    if (path === '/api/admin/ops/status') {
      return Response.json({
        enabled: true,
        target_db: 'feed_bench',
        target_label: '隔离压测库 (feed_bench)',
        target_base_url: 'http://nginx:8080',
        limit_mode: 'protected',
        current_task: taskRunning
          ? {
              id: 'seed-1',
              kind: 'seed',
              title: 'Seed 造数（small）',
              status: 'succeeded',
              started_at: '2026-12-29T10:00:00Z',
              exit_code: 0,
              logs: ['>>> Seed 造数完成'],
            }
          : null,
        recent_tasks: [],
        latest_seed: null,
      })
    }
    if (path === '/api/admin/ops/seed/estimate') {
      posts.push({ path, body: JSON.parse(String(init?.body)) })
      return Response.json({
        scale: 'small',
        users: 1000,
        big_threshold: 80,
        follows: 47000,
        posts: 20000,
        likes: 3000,
        comments: 1000,
        notifications: 820,
        direct_messages: 250,
        est_disk_mb: 23.7,
        est_ram_mb: 19.4,
        est_duration_sec: 2.4,
      })
    }
    if (path === '/api/admin/ops/seed/run') {
      taskRunning = true
      posts.push({ path, body: JSON.parse(String(init?.body)) })
      return Response.json(
        { id: 'seed-1', kind: 'seed', status: 'running' },
        { status: 202 },
      )
    }
    return new Response(null, { status: 404 })
  })

  mountAt('/admin/seed')
  await screen.findByText('隔离压测库 (feed_bench)')
  fireEvent.click(
    screen.getByRole('button', { name: '预估资源占用（只读）' }),
  )
  await screen.findByText(/约 23\.7 MiB/)

  const runBtn = screen.getByRole('button', {
    name: '开始 Seed 造数',
  }) as HTMLButtonElement
  expect(runBtn.disabled).toBe(true)

  fireEvent.change(screen.getByPlaceholderText('输入 feed_bench'), {
    target: { value: 'feed_bench' },
  })
  expect(runBtn.disabled).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: /自定义规模/ }))
  expect(screen.queryByText(/约 23\.7 MiB/)).toBeNull()
  expect(runBtn.disabled).toBe(true)
  const users = screen.getByLabelText(/自定义用户数/)
  fireEvent.change(users, { target: { value: '' } })
  fireEvent.change(screen.getByPlaceholderText('输入 feed_bench'), {
    target: { value: 'feed_bench' },
  })
  expect(runBtn.disabled).toBe(true)
  fireEvent.change(users, { target: { value: '1000' } })
  expect(runBtn.disabled).toBe(true)
  fireEvent.change(screen.getByPlaceholderText('输入 feed_bench'), {
    target: { value: 'feed_bench' },
  })
  fireEvent.click(runBtn)

  await screen.findByText('>>> Seed 造数完成')
  expect(posts.some((p) => p.path === '/api/admin/ops/seed/run')).toBe(
    true,
  )
})

test('管理员在 /admin/bench 可启动 k6 场景并查看历史中文报告详情', async () => {
  let launched: Record<string, unknown> | null = null
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    if (path === '/api/me')
      return Response.json({ handle: 'boss', is_admin: true })
    if (path === '/api/admin/session-cookie')
      return new Response(null, { status: 204 })
    if (path === '/api/admin/ops/status') {
      return Response.json({
        enabled: true,
        target_db: 'feed_bench',
        target_label: '隔离压测库 (feed_bench)',
        target_base_url: 'http://nginx:8080',
        limit_mode: 'protected',
        current_task: null,
        recent_tasks: [],
        latest_seed: {
          scale: 'small',
          seed: 1,
          users: 1000,
          big_threshold: 80,
          celebrities_count: 66,
          active_users_count: 138,
          normal_users_count: 786,
          follows: 48894,
          base_posts: 20000,
          total_posts: 20006,
          likes: 3000,
          top_post_likes: 243,
          comments: 1000,
          root_comments: 700,
          reply_comments: 300,
          mention_comments: 113,
          elapsed_seconds: 1.4,
          anchor_time: '2026-06-01T12:00:00Z',
        },
      })
    }
    if (path === '/api/admin/ops/bench/scenarios') {
      return Response.json({
        scenarios: [
          {
            id: 'S08',
            name: '全业务中文混合读写',
            script: 'scenarios/s08_mixed_workload.js',
            description: '85% 读 + 15% 写综合压测',
            supports_cache_mode: false,
            default_rate: 25,
            default_duration_sec: 20,
          },
        ],
      })
    }
    if (path === '/api/admin/ops/bench/reports') {
      return Response.json({
        reports: [
          {
            id: 's08-r25-demo',
            mode: 'ops',
            scenario: 'S08',
            title: '全业务中文混合读写',
            timestamp: '2026-12-29T10:00:00Z',
            scale: 'small',
            target_rate: 25,
            requests: 500,
            success_rps: 25,
            success_rate_pct: 100,
            p50_ms: 2.8,
            p95_ms: 6.4,
            p99_ms: 11.2,
            rate_limited: 0,
            server_errors: 0,
          },
        ],
      })
    }
    if (path === '/api/admin/ops/bench/reports/s08-r25-demo') {
      return Response.json({
        id: 's08-r25-demo',
        mode: 'ops',
        markdown: '# Feed 压测报告\n成功吞吐 25.0 req/s',
        data: {
          checks: 1,
          check_details: [
            {
              name: '关注流返回 200',
              passes: 250,
              fails: 0,
              rate: 100,
            },
          ],
        },
      })
    }
    if (path === '/api/admin/ops/bench/run') {
      launched = JSON.parse(String(init?.body)) as Record<
        string,
        unknown
      >
      return Response.json(
        { id: 'bench-1', kind: 'bench', status: 'running' },
        { status: 202 },
      )
    }
    return new Response(null, { status: 404 })
  })

  mountAt('/admin/bench')
  await screen.findByText('25.0 req/s')
  fireEvent.click(screen.getByRole('button', { name: '查看详情' }))
  await screen.findByText('关注流返回 200')
  await screen.findByText(/成功吞吐 25\.0 req\/s/)

  fireEvent.click(screen.getByRole('button', { name: '启动 k6 压测' }))
  await waitFor(() =>
    expect(launched).toMatchObject({
      scenario: 'S08',
      rate: 25,
      duration_sec: 20,
    }),
  )
})

test.each(['seed', 'bench'])(
  '未连接隔离环境时 %s 页面禁止执行',
  async (page) => {
    const calls: string[] = []
    vi.stubGlobal('fetch', async (path: string) => {
      calls.push(path)
      if (path === '/api/me')
        return Response.json({ handle: 'boss', is_admin: true })
      if (path === '/api/admin/session-cookie')
        return new Response(null, { status: 204 })
      if (path === '/api/admin/ops/status')
        return Response.json({
          enabled: false,
          target_db: '',
          target_label: '未连接隔离压测环境',
          recent_tasks: [],
        })
      return new Response(null, { status: 503 })
    })
    mountAt('/admin/' + page)
    await screen.findByText('请先连接隔离压测环境 feed_bench。')
    expect(
      screen.queryByRole('button', { name: /确认重置并造数|启动压测/ }),
    ).toBeNull()
    expect(
      calls.filter((p) => p.startsWith('/api/admin/ops/')),
    ).toEqual(['/api/admin/ops/status'])
  },
)

test('大屏鉴权失败时保留指标，重试成功后再展示大屏与链接', async () => {
  let synced = false
  vi.stubGlobal('fetch', async (path: string) => {
    if (path === '/api/me')
      return Response.json({ handle: 'boss', is_admin: true })
    if (path === '/api/admin/session-cookie')
      return new Response(null, { status: synced ? 204 : 503 })
    return Response.json({
      available: true,
      alerts: [],
      targets: [],
      metrics: { qps: 7 },
      grafana_embed_url: '/grafana/d/feed/feed',
      grafana_full_url: '/grafana/d/feed/feed',
    })
  })
  mountAt('/admin/monitoring')
  await screen.findByText('7.0 req/s')
  expect(screen.queryByTitle('Grafana 监控大屏')).toBeNull()
  expect(screen.queryByText('全屏打开 Grafana')).toBeNull()
  synced = true
  fireEvent.click(await screen.findByText('重新验证权限'))
  await screen.findByTitle('Grafana 监控大屏')
})

test.each(['seed', 'bench'])(
  '在 %s 页面中止任务必须带上当前任务 ID',
  async (page) => {
    let cancelled: unknown
    vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
      if (path === '/api/me')
        return Response.json({ handle: 'boss', is_admin: true })
      if (path === '/api/admin/ops/status')
        return Response.json({
          enabled: true,
          target_db: 'feed_bench',
          current_task: {
            id: 'bench-123',
            kind: 'bench',
            title: '测试',
            status: 'running',
          },
        })
      if (path === '/api/admin/ops/tasks/cancel') {
        cancelled = JSON.parse(String(init?.body))
        return new Response(null, { status: 204 })
      }
      return Response.json({})
    })
    mountAt('/admin/' + page)
    fireEvent.click(
      await screen.findByRole('button', { name: '中止任务' }),
    )
    await waitFor(() =>
      expect(cancelled).toEqual({ task_id: 'bench-123' }),
    )
  },
)

test.each([
  { state: 'pending', expected: '1 项观察中' },
  { state: 'unknown', expected: '1 项评估异常' },
  { state: '', expected: '读取失败' },
])(
  '告警状态 $expected 不应显示全部正常',
  async ({ state, expected }) => {
    vi.stubGlobal('fetch', async (path: string) => {
      if (path === '/api/me')
        return Response.json({ handle: 'boss', is_admin: true })
      if (path === '/api/admin/session-cookie')
        return new Response(null, { status: 204 })
      return Response.json({
        available: true,
        metrics: {},
        targets: [],
        alerts: state ? [{ name: 'test', state }] : [],
        alerts_error: state ? undefined : '规则接口超时',
      })
    })
    mountAt('/admin/monitoring')
    await screen.findByText(expected)
    expect(screen.queryByText(/全部正常/)).toBeNull()
  },
)

test('无造数摘要时拒绝压测，S04 冷启动强制禁用预热', async () => {
  let ready = false
  let launched: unknown
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    if (path === '/api/me')
      return Response.json({ handle: 'boss', is_admin: true })
    if (path === '/api/admin/ops/status')
      return Response.json({
        enabled: true,
        target_db: 'feed_bench',
        big_threshold: 80,
        latest_seed: ready
          ? { users: 1000, scale: 'small', big_threshold: 80 }
          : null,
      })
    if (path.endsWith('/scenarios'))
      return Response.json({
        scenarios: [
          {
            id: 'S04',
            name: '探针',
            supports_cache_mode: true,
            default_rate: 10,
            default_duration_sec: 15,
          },
        ],
      })
    if (path.endsWith('/bench/run')) {
      launched = JSON.parse(String(init?.body))
      return Response.json({})
    }
    return Response.json({})
  })
  mountAt('/admin/bench')
  fireEvent.click(
    await screen.findByRole('button', { name: /S04 · 探针/ }),
  )
  const run = screen.getByRole('button', {
    name: '启动 k6 压测',
  }) as HTMLButtonElement
  expect(run.disabled).toBe(true)
  ready = true
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await waitFor(() => expect(run.disabled).toBe(false))
  fireEvent.click(screen.getByText('冷启动（不预热）'))
  expect(
    (screen.getByLabelText(/预热时长/) as HTMLInputElement).disabled,
  ).toBe(true)
  fireEvent.click(run)
  await waitFor(() =>
    expect(launched).toMatchObject({
      scenario: 'S04',
      warmup_sec: 0,
      cache_mode: 'cold',
    }),
  )
})
