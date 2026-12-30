import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  AlertTriangle,
  CheckCircle2,
  ExternalLink,
  RefreshCw,
} from 'lucide-react'
import { useState } from 'react'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import { useSession } from '../../lib/api'
import {
  fetchMonitoring,
  useAdminCookieSync,
  type MonitoringAlert,
} from './opsApi'

function fmt(val: number | null | undefined, digits = 1, unit = '') {
  if (val === null || val === undefined || Number.isNaN(val))
    return '--'
  return `${val.toFixed(digits)}${unit}`
}

function fmtPool(
  use: number | null | undefined,
  max: number | null | undefined,
) {
  if (use === null || use === undefined) return '--'
  if (max === null || max === undefined || max <= 0)
    return String(Math.round(use))
  return `${Math.round(use)} / ${Math.round(max)}`
}

function alertBadge(alert: MonitoringAlert) {
  if (alert.state === 'firing') {
    return {
      text: `告警中 (${alert.active_count || 1})`,
      cls: 'bg-red-500/15 text-red-700 dark:text-red-300',
    }
  }
  if (alert.state === 'pending') {
    return {
      text: '观察中',
      cls: 'bg-amber-500/15 text-amber-700 dark:text-amber-300',
    }
  }
  return {
    text: alert.state === 'inactive' ? '正常' : '评估异常',
    cls: 'bg-hover text-mute',
  }
}

function summarizeAlerts(alerts: MonitoringAlert[], error?: string) {
  if (error) return { healthy: false, text: '读取失败' }
  if (!alerts.length) return { healthy: false, text: '暂无规则' }
  const counts = { 告警中: 0, 观察中: 0, 评估异常: 0 }
  for (const { state } of alerts) {
    if (state === 'firing') counts.告警中++
    else if (state === 'pending') counts.观察中++
    else if (state !== 'inactive') counts.评估异常++
  }
  const issues = Object.entries(counts).filter(([, count]) => count > 0)
  if (!issues.length)
    return { healthy: true, text: `${alerts.length} 项全部正常` }
  return {
    healthy: false,
    text: issues
      .map(([label, count]) => `${count} 项${label}`)
      .join(' · '),
  }
}

export function MonitoringPage() {
  const session = useSession()
  const [autoRefresh, setAutoRefresh] = useState(true)
  const [iframeKey, setIframeKey] = useState(0)
  const cookieSync = useAdminCookieSync(true)
  const cookieReady = cookieSync.isSuccess

  const query = useQuery({
    queryKey: ['admin', 'monitoring', session?.handle],
    queryFn: ({ signal }) => fetchMonitoring(signal),
    retry: false,
    staleTime: 0,
    refetchInterval: autoRefresh ? 10_000 : false,
  })

  const data = query.data
  const alertSummary = summarizeAlerts(
    data?.alerts ?? [],
    data?.alerts_error,
  )

  return (
    <div className="space-y-6 px-4 py-6 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold">
            <Activity size={20} aria-hidden />
            系统监控（Prometheus + Grafana）
          </h1>
          <p className="mt-1 text-sm text-mute">
            实时采集
            API、Worker、主从数据库连接池、时间线缓存与中文告警状态。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <label className="inline-flex cursor-pointer items-center gap-2 rounded-full border border-line px-3 py-1.5 text-sm">
            <input
              type="checkbox"
              checked={autoRefresh}
              onChange={(e) => setAutoRefresh(e.target.checked)}
            />
            每 10 秒自动刷新
          </label>
          <button
            type="button"
            className="btn-quiet inline-flex items-center gap-1.5"
            disabled={query.isFetching}
            onClick={() => {
              void query.refetch()
              setIframeKey((k) => k + 1)
            }}
          >
            <RefreshCw
              size={15}
              className={
                query.isFetching ? 'motion-safe:animate-spin' : ''
              }
            />
            刷新
          </button>
          {cookieReady && data?.available && data.grafana_full_url && (
            <a
              href={data.grafana_full_url}
              target="_blank"
              rel="noreferrer"
              className="btn inline-flex items-center gap-1.5 text-sm"
            >
              <ExternalLink size={15} aria-hidden />
              全屏打开 Grafana
            </a>
          )}
        </div>
      </div>

      {query.isPending ? (
        <Skeletons />
      ) : query.isError ? (
        <Failed error={query.error} retry={query.refetch} />
      ) : !data || !data.available ? (
        <Notice title="暂未连接到 Prometheus">
          <p>
            {data?.reason ??
              '请确认 prometheus 容器已启动并配置 PROMETHEUS_URL。'}
          </p>
        </Notice>
      ) : (
        <>
          <section
            aria-label="核心运行指标"
            className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4"
          >
            {[
              {
                label: '实时吞吐 (1m)',
                value: fmt(data.metrics.qps, 1, ' req/s'),
                sub: `429 限流 ${fmt(data.metrics.rate_limited_rps, 2, '/s')} · 5xx ${fmt(data.metrics.server_error_rps, 2, '/s')}`,
              },
              {
                label: '2xx 业务成功率 (5m)',
                value: fmt(data.metrics.success_rate_pct, 2, '%'),
                sub: `成功延迟 P95 ${fmt(data.metrics.p95_ms, 1, 'ms')} / P99 ${fmt(data.metrics.p99_ms, 1, 'ms')}`,
              },
              {
                label: '主 / 从数据库连接池',
                value: `主 ${fmtPool(data.metrics.db_primary_in_use, data.metrics.db_primary_max)}`,
                sub: `从 ${fmtPool(data.metrics.db_replica_in_use, data.metrics.db_replica_max)} · 缓存命中 ${fmt(data.metrics.timeline_hit_pct, 1, '%')}`,
              },
              {
                label: '异步任务与实时连接',
                value: `待执行 ${fmt(data.metrics.jobs_waiting, 0)}`,
                sub: `死信 ${fmt(data.metrics.jobs_dead, 0)} · SSE 在线 ${fmt(data.metrics.live_streams, 0)}`,
              },
            ].map((card) => (
              <div
                key={card.label}
                className="rounded-2xl border border-line p-4"
              >
                <p className="text-xs text-mute">{card.label}</p>
                <p className="mt-1 text-2xl font-semibold tabular-nums">
                  {card.value}
                </p>
                <p className="mt-1 text-xs text-mute">{card.sub}</p>
              </div>
            ))}
          </section>

          <section className="grid gap-4 lg:grid-cols-2">
            <div className="rounded-2xl border border-line p-4">
              <div className="flex items-center justify-between">
                <h2 className="text-sm font-semibold">
                  采集目标健康状态
                </h2>
                <span className="text-xs text-mute">
                  共 {data.targets.length} 个目标
                </span>
              </div>
              {data.targets.length === 0 ? (
                <p className="mt-3 text-sm text-mute">
                  暂无活跃采集目标。
                </p>
              ) : (
                <ul className="mt-3 divide-y divide-line text-sm">
                  {data.targets.map((t) => (
                    <li
                      key={`${t.job}-${t.instance}`}
                      className="flex items-center justify-between gap-2 py-2"
                    >
                      <div className="min-w-0">
                        <span className="font-medium">{t.job}</span>
                        <span className="ml-2 text-xs text-mute">
                          {t.instance}
                        </span>
                        {t.last_error && (
                          <p className="truncate text-xs text-red-700 dark:text-red-300">
                            {t.last_error}
                          </p>
                        )}
                      </div>
                      <span
                        className={
                          'shrink-0 rounded-full px-2 py-0.5 text-xs font-medium ' +
                          (t.health === 'up'
                            ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
                            : 'bg-red-500/15 text-red-700 dark:text-red-300')
                        }
                      >
                        {t.health === 'up' ? '在线' : '异常'}
                      </span>
                    </li>
                  ))}
                </ul>
              )}
            </div>

            <div className="rounded-2xl border border-line p-4">
              <div className="flex items-center justify-between">
                <h2 className="flex items-center gap-1.5 text-sm font-semibold">
                  {!alertSummary.healthy ? (
                    <AlertTriangle
                      size={15}
                      className="text-red-600 dark:text-red-400"
                    />
                  ) : (
                    <CheckCircle2
                      size={15}
                      className="text-emerald-600 dark:text-emerald-400"
                    />
                  )}
                  Prometheus 中文告警规则
                </h2>
                <span className="text-xs text-mute">
                  {alertSummary.text}
                </span>
              </div>
              {data.alerts.length === 0 ? (
                <p className="mt-3 text-sm text-mute">
                  {data.alerts_error ?? '未加载告警规则。'}
                </p>
              ) : (
                <ul className="mt-3 max-h-60 divide-y divide-line overflow-y-auto text-sm">
                  {data.alerts.map((a) => {
                    const badge = alertBadge(a)
                    return (
                      <li
                        key={a.name}
                        className="flex items-start justify-between gap-2 py-2"
                      >
                        <div className="min-w-0">
                          <p className="font-medium">
                            {a.summary || a.name}
                          </p>
                          <p className="text-xs text-mute">{a.name}</p>
                        </div>
                        <span
                          className={
                            'shrink-0 rounded-full px-2 py-0.5 text-xs ' +
                            badge.cls
                          }
                        >
                          {badge.text}
                        </span>
                      </li>
                    )
                  })}
                </ul>
              )}
            </div>
          </section>

          <section className="overflow-hidden rounded-2xl border border-line">
            <div className="flex items-center justify-between border-b border-line px-4 py-3">
              <div>
                <h2 className="text-sm font-semibold">
                  Grafana 简体中文监控大屏
                </h2>
                <p className="text-xs text-mute">
                  经 Nginx
                  管理员鉴权代理加载，普通用户与游客无法直接访问
                  <code>/grafana/</code>。
                </p>
              </div>
              {cookieReady && (
                <a
                  href={data.grafana_full_url}
                  target="_blank"
                  rel="noreferrer"
                  className="btn-quiet inline-flex items-center gap-1 text-xs"
                >
                  新窗口打开
                  <ExternalLink size={13} aria-hidden />
                </a>
              )}
            </div>
            {cookieSync.isError ? (
              <div role="alert" className="p-8 text-center text-sm">
                Grafana 管理员权限验证失败。
                <button
                  type="button"
                  className="btn-quiet"
                  onClick={() => void cookieSync.refetch()}
                >
                  重新验证权限
                </button>
              </div>
            ) : cookieReady ? (
              <iframe
                key={iframeKey}
                title="Grafana 监控大屏"
                src={data.grafana_embed_url}
                className="h-[720px] w-full bg-paper"
              />
            ) : (
              <div className="p-8 text-center text-sm text-mute">
                正在验证监控大屏管理员权限…
              </div>
            )}
          </section>
        </>
      )}
    </div>
  )
}
