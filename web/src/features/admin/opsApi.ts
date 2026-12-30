import {
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { request, useSession, type Me } from '../../lib/api'
import { errorText } from '../../lib/messages'
import { toast } from '../../lib/toast'

export type MonitoringTarget = {
  job: string
  instance: string
  health: string
  last_scrape: string
  last_error?: string
}

export type MonitoringAlert = {
  name: string
  state: 'inactive' | 'pending' | 'firing' | string
  severity: string
  summary: string
  description?: string
  active_count: number
}

export type MonitoringMetrics = {
  qps: number | null
  success_rate_pct: number | null
  p95_ms: number | null
  p99_ms: number | null
  rate_limited_rps: number | null
  server_error_rps: number | null
  db_primary_in_use: number | null
  db_primary_max: number | null
  db_replica_in_use: number | null
  db_replica_max: number | null
  timeline_hit_pct: number | null
  jobs_waiting: number | null
  jobs_dead: number | null
  live_streams: number | null
}

export type MonitoringSnapshot = {
  available: boolean
  reason?: string
  prometheus_configured: boolean
  grafana_embed_url: string
  grafana_full_url: string
  scraped_at: string
  targets: MonitoringTarget[]
  alerts: MonitoringAlert[]
  alerts_error?: string
  metrics: MonitoringMetrics
}

export type OpsTask = {
  id: string
  kind: 'seed' | 'bench'
  title: string
  status: 'running' | 'succeeded' | 'failed' | 'cancelled'
  actor?: string
  started_at: string
  finished_at?: string
  exit_code: number
  error?: string
  report_id?: string
  logs?: string[]
}

export type SeedSummary = {
  scale: string
  seed: number
  users: number
  big_threshold: number
  celebrities_count: number
  active_users_count: number
  normal_users_count: number
  follows: number
  base_posts: number
  total_posts: number
  likes: number
  top_post_likes: number
  comments: number
  root_comments: number
  reply_comments: number
  mention_comments: number
  notifications?: {
    total: number
    read: number
    unread: number
  }
  direct_messages?: {
    total: number
    mutual_messages: number
    stranger_messages: number
  }
  media?: {
    enabled: boolean
    image_posts: number
    video_posts: number
    total_media_rows: number
  }
  redis?: {
    enabled: boolean
    seen_users: number
    seen_entries: number
    hot_posts: number
  }
  storage?: {
    database_bytes: number
    go_alloc_peak_mb: number
  }
  elapsed_seconds: number
  anchor_time: string
}

export type OpsStatus = {
  big_threshold?: number
  enabled: boolean
  target_db: string
  target_label: string
  target_base_url: string
  limit_mode: string
  current_task: OpsTask | null
  recent_tasks: OpsTask[]
  latest_seed: SeedSummary | null
}

export type SeedEstimate = {
  scale: string
  users: number
  big_threshold: number
  follows: number
  posts: number
  likes: number
  comments: number
  notifications: number
  direct_messages: number
  est_disk_mb: number
  est_ram_mb: number
  est_duration_sec: number
}

export type SeedParams = {
  scale?: string
  users?: number
  seed?: number
  big_threshold?: number
  media_images?: number
  media_videos?: number
  skip_redis?: boolean
  confirm?: string
}

export type BenchScenario = {
  id: string
  name: string
  script: string
  description: string
  supports_cache_mode: boolean
  default_rate: number
  default_duration_sec: number
}

export type BenchParams = {
  scenario: string
  rate: number
  warmup_sec: number
  duration_sec: number
  cache_mode: 'hot' | 'cold'
}

export type ReportSummary = {
  id: string
  mode: string
  scenario: string
  title: string
  timestamp: string
  scale: string
  target_rate: number
  requests: number
  success_rps: number
  success_rate_pct: number
  p50_ms: number | null
  p95_ms: number | null
  p99_ms: number | null
  rate_limited: number
  server_errors: number
}

export type ReportDetail = {
  id: string
  mode: string
  markdown: string
  data: {
    check_details?: Array<{
      name: string
      passes: number
      fails: number
      rate: number
    }>
  }
}

export function syncAdminCookie(signal?: AbortSignal) {
  return request<void>(
    '/admin/session-cookie',
    { method: 'POST', signal },
    0,
  )
}

export function fetchMonitoring(signal?: AbortSignal) {
  return request<MonitoringSnapshot>(
    '/admin/ops/monitoring',
    { signal },
    0,
  )
}

function fetchOpsStatus(signal?: AbortSignal) {
  return request<OpsStatus>('/admin/ops/status', { signal }, 0)
}

export function estimateSeed(params: SeedParams) {
  return request<SeedEstimate>(
    '/admin/ops/seed/estimate',
    { method: 'POST', json: params },
    0,
  )
}

export function runSeed(params: SeedParams) {
  return request<OpsTask>(
    '/admin/ops/seed/run',
    { method: 'POST', json: params },
    0,
  )
}

export function fetchScenarios(signal?: AbortSignal) {
  return request<{ scenarios: BenchScenario[] }>(
    '/admin/ops/bench/scenarios',
    { signal },
    0,
  )
}

export function runBench(params: BenchParams) {
  return request<OpsTask>(
    '/admin/ops/bench/run',
    { method: 'POST', json: params },
    0,
  )
}

function cancelOpsTask(taskId: string) {
  return request<void>(
    '/admin/ops/tasks/cancel',
    { method: 'POST', json: { task_id: taskId } },
    0,
  )
}

export function fetchReports(signal?: AbortSignal) {
  return request<{ reports: ReportSummary[] }>(
    '/admin/ops/bench/reports',
    { signal },
    0,
  )
}

export function fetchReportDetail(id: string, signal?: AbortSignal) {
  return request<ReportDetail>(
    `/admin/ops/bench/reports/${encodeURIComponent(id)}`,
    { signal },
    0,
  )
}

export function useAdminMe() {
  const session = useSession()
  const me = useQuery({
    queryKey: ['me', session?.handle],
    queryFn: ({ signal }) => request<Me>('/me', { signal }),
    enabled: !!session,
    retry: false,
    staleTime: 0,
  })
  return {
    session,
    me,
    isAdmin: Boolean(session && me.data?.is_admin),
  }
}

// 同一访问令牌下通过 React Query 去重，确保只同步一次 /grafana 鉴权 Cookie。
export function useAdminCookieSync(enabled: boolean) {
  const session = useSession()
  return useQuery({
    queryKey: ['admin', 'session-cookie', session?.token],
    queryFn: async ({ signal }) => {
      await syncAdminCookie(signal)
      return true
    },
    enabled: enabled && Boolean(session?.token),
    retry: false,
    staleTime: Infinity,
  })
}

// Seed 和 k6 共用执行器的同一个任务槽。中止后即使遇到旧任务冲突，也要刷新当前状态。
export function useOpsTask() {
  const client = useQueryClient()
  const session = useSession()
  const queryKey = ['admin', 'ops', 'status', session?.handle]
  const statusQuery = useQuery({
    queryKey,
    queryFn: ({ signal }) => fetchOpsStatus(signal),
    retry: false,
    staleTime: 0,
    refetchInterval: (q) =>
      q.state.data?.current_task?.status === 'running' ? 1500 : false,
  })
  const refreshStatus = () => client.invalidateQueries({ queryKey })
  const cancelMut = useMutation({
    mutationFn: cancelOpsTask,
    onSuccess: () => {
      toast('已发送中止指令')
    },
    onError: (err) => {
      toast(errorText(err, '中止任务失败。'))
    },
    onSettled: refreshStatus,
  })
  const status = statusQuery.data
  const task = status?.current_task
  return {
    statusQuery,
    status,
    task,
    running: task?.status === 'running',
    cancelMut,
    refreshStatus,
  }
}
