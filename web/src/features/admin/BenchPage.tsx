import {
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { FileText, Gauge, Play, RefreshCw, Square } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import { useSession } from '../../lib/api'
import { errorText } from '../../lib/messages'
import { toast } from '../../lib/toast'
import { TaskLogPanel } from './AdminShell'
import {
  cancelOpsTask,
  fetchOpsStatus,
  fetchReportDetail,
  fetchReports,
  fetchScenarios,
  runBench,
  type BenchScenario,
} from './opsApi'

function fmtMs(v: number | null | undefined) {
  if (v === null || v === undefined || Number.isNaN(v)) return '--'
  return `${v.toFixed(1)} ms`
}

export function BenchPage() {
  const client = useQueryClient()
  const session = useSession()
  const [scenario, setScenario] = useState('S08')
  const [rate, setRate] = useState('25')
  const [warmupSec, setWarmupSec] = useState('5')
  const [durationSec, setDurationSec] = useState('20')
  const [cacheMode, setCacheMode] = useState<'hot' | 'cold'>('hot')
  const [selectedReport, setSelectedReport] = useState<string | null>(
    null,
  )

  const statusQuery = useQuery({
    queryKey: ['admin', 'ops', 'status', session?.handle],
    queryFn: ({ signal }) => fetchOpsStatus(signal),
    retry: false,
    staleTime: 0,
    refetchInterval: (q) =>
      q.state.data?.current_task?.status === 'running' ? 1500 : false,
  })

  const scenariosQuery = useQuery({
    queryKey: ['admin', 'ops', 'scenarios', session?.handle],
    enabled: statusQuery.data?.enabled === true,
    queryFn: ({ signal }) => fetchScenarios(signal),
    retry: false,
    staleTime: 60_000,
  })

  const reportsQuery = useQuery({
    queryKey: ['admin', 'ops', 'reports', session?.handle],
    enabled: statusQuery.data?.enabled === true,
    queryFn: ({ signal }) => fetchReports(signal),
    retry: false,
    staleTime: 0,
  })

  const detailQuery = useQuery({
    queryKey: [
      'admin',
      'ops',
      'report',
      session?.handle,
      selectedReport,
    ],
    queryFn: ({ signal }) => fetchReportDetail(selectedReport!, signal),
    enabled:
      statusQuery.data?.enabled === true && Boolean(selectedReport),
    retry: false,
  })

  const coldProbe = scenario === 'S04' && cacheMode === 'cold'
  const runMut = useMutation({
    mutationFn: () =>
      runBench({
        scenario,
        rate: Number(rate),
        warmup_sec: coldProbe ? 0 : Number(warmupSec),
        duration_sec: Number(durationSec),
        cache_mode: coldProbe ? 'cold' : 'hot',
      }),
    onSuccess: () => {
      toast(`已启动 k6 压测：${scenario}`)
      void client.invalidateQueries({
        queryKey: ['admin', 'ops', 'status'],
      })
    },
    onError: (err) => {
      toast(errorText(err, '启动压测失败，请确认已先执行 Seed 造数。'))
    },
  })

  const cancelMut = useMutation({
    mutationFn: cancelOpsTask,
    onSuccess: () => {
      toast('已发送中止指令')
      void client.invalidateQueries({
        queryKey: ['admin', 'ops', 'status'],
      })
    },
    onError: (err) => {
      toast(errorText(err, '中止任务失败。'))
      void client.invalidateQueries({
        queryKey: ['admin', 'ops', 'status'],
      })
    },
  })

  const status = statusQuery.data
  const task = status?.current_task
  const running = task?.status === 'running'
  const lastCompletedReport = useRef<string | null>(null)

  useEffect(() => {
    if (
      task?.kind === 'bench' &&
      task.status !== 'running' &&
      task.report_id &&
      lastCompletedReport.current !== task.report_id
    ) {
      lastCompletedReport.current = task.report_id
      void client.invalidateQueries({
        queryKey: ['admin', 'ops', 'reports'],
      })
    }
  }, [client, task?.kind, task?.report_id, task?.status])
  const scenarios = scenariosQuery.data?.scenarios ?? []
  const currentScenario: BenchScenario | undefined = scenarios.find(
    (s) => s.id === scenario,
  )
  const reports = reportsQuery.data?.reports ?? []
  const datasetReady =
    Boolean(status?.latest_seed) &&
    (!status?.big_threshold ||
      status.latest_seed?.big_threshold === status.big_threshold)
  const canRun =
    status?.enabled === true &&
    status.target_db === 'feed_bench' &&
    datasetReady &&
    !!currentScenario &&
    !scenariosQuery.isError &&
    !running &&
    !runMut.isPending

  function pickScenario(item: BenchScenario) {
    setScenario(item.id)
    setRate(String(item.default_rate))
    setDurationSec(String(item.default_duration_sec))
  }

  return (
    <div className="space-y-6 px-4 py-6 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold">
            <Gauge size={20} aria-hidden />
            k6 中文业务场景压测台
          </h1>
          <p className="mt-1 text-sm text-mute">
            内置 S01～S10
            完整中文社区场景，自动签发短效测试令牌并输出中文性能报告。
          </p>
        </div>
        <button
          type="button"
          className="btn-quiet inline-flex items-center gap-1.5"
          disabled={statusQuery.isFetching || reportsQuery.isFetching}
          onClick={() => {
            void statusQuery.refetch()
            if (status?.enabled) void reportsQuery.refetch()
          }}
        >
          <RefreshCw
            size={15}
            className={
              statusQuery.isFetching || reportsQuery.isFetching
                ? 'motion-safe:animate-spin'
                : ''
            }
          />
          刷新
        </button>
      </div>

      {statusQuery.isPending ? (
        <Skeletons />
      ) : statusQuery.isError ? (
        <Failed error={statusQuery.error} retry={statusQuery.refetch} />
      ) : !status ? null : (
        <>
          <section className="grid gap-3 sm:grid-cols-3">
            <div className="rounded-2xl border border-line p-4">
              <p className="text-xs text-mute">压测目标网关</p>
              <p className="mt-1 font-semibold">
                {status.target_base_url}
              </p>
              <p className="mt-1 text-xs text-mute">
                {status.target_label}
              </p>
            </div>
            <div className="rounded-2xl border border-line p-4">
              <p className="text-xs text-mute">当前数据与限流模式</p>
              <p className="mt-1 font-semibold">
                {status.latest_seed
                  ? `${status.latest_seed.scale}（${status.latest_seed.users.toLocaleString()} 用户）`
                  : '尚未检测到造数摘要'}
              </p>
              <p className="mt-1 text-xs text-mute">
                限流模式：{status.limit_mode}
              </p>
            </div>
            <div className="rounded-2xl border border-line p-4">
              <p className="text-xs text-mute">任务状态</p>
              <p className="mt-1 font-semibold">
                {running ? `运行中：${task?.title}` : '空闲'}
              </p>
              <p className="mt-1 text-xs text-mute">
                {status.enabled && (
                  <>
                    压测曲线请查看本机{' '}
                    <a
                      href="http://127.0.0.1:13000/d/feed/feed"
                      target="_blank"
                      rel="noreferrer"
                      className="underline"
                    >
                      隔离环境 Grafana
                    </a>
                    。系统监控页展示当前业务站点。
                  </>
                )}
              </p>
            </div>
          </section>

          <div className="grid gap-6 lg:grid-cols-[1.4fr_1fr]">
            <section className="space-y-3 rounded-2xl border border-line p-5">
              <h2 className="text-base font-semibold">
                1. 选择压测场景（S01～S10）
              </h2>
              {scenariosQuery.isError && (
                <Failed
                  error={scenariosQuery.error}
                  retry={scenariosQuery.refetch}
                />
              )}
              <div className="grid gap-2 sm:grid-cols-2">
                {scenarios.map((s) => (
                  <button
                    key={s.id}
                    type="button"
                    aria-pressed={scenario === s.id}
                    className={
                      'rounded-xl border p-3 text-left transition ' +
                      (scenario === s.id
                        ? 'border-ink bg-hover'
                        : 'border-line hover:bg-hover/60')
                    }
                    onClick={() => pickScenario(s)}
                  >
                    <p className="text-sm font-semibold">
                      {s.id} · {s.name}
                    </p>
                    <p className="mt-0.5 text-xs text-mute">
                      {s.description}
                    </p>
                  </button>
                ))}
              </div>
            </section>

            <section className="space-y-4 rounded-2xl border border-line p-5">
              <h2 className="text-base font-semibold">
                2. 压测参数与启动
              </h2>
              {!status.enabled ? (
                <Notice title="当前环境已关闭 k6 运维开关">
                  <p>请先连接隔离压测环境 feed_bench。</p>
                </Notice>
              ) : (
                <form
                  className="space-y-4"
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (canRun) runMut.mutate()
                  }}
                >
                  <div className="rounded-xl bg-hover px-3.5 py-2.5 text-sm">
                    <span className="font-semibold">
                      {currentScenario
                        ? `${currentScenario.id} · ${currentScenario.name}`
                        : scenario}
                    </span>
                    {currentScenario && (
                      <p className="mt-0.5 text-xs text-mute">
                        {currentScenario.description}
                      </p>
                    )}
                  </div>

                  <div className="grid gap-3 sm:grid-cols-3">
                    <label className="block text-sm">
                      目标速率 (iter/s)
                      <input
                        className="field mt-1"
                        type="number"
                        required
                        min={1}
                        max={500}
                        value={rate}
                        onChange={(e) => setRate(e.target.value)}
                      />
                    </label>
                    <label className="block text-sm">
                      预热时长 (秒)
                      <input
                        className="field mt-1"
                        type="number"
                        required
                        min={0}
                        max={30}
                        disabled={coldProbe}
                        value={coldProbe ? '0' : warmupSec}
                        onChange={(e) => setWarmupSec(e.target.value)}
                      />
                    </label>
                    <label className="block text-sm">
                      稳态时长 (秒)
                      <input
                        className="field mt-1"
                        type="number"
                        required
                        min={5}
                        max={120}
                        value={durationSec}
                        onChange={(e) => setDurationSec(e.target.value)}
                      />
                    </label>
                  </div>

                  {currentScenario?.supports_cache_mode && (
                    <div className="space-y-1 text-sm">
                      <span>缓存模式（S04 专用）</span>
                      <div className="flex gap-2">
                        {(['hot', 'cold'] as const).map((mode) => (
                          <button
                            key={mode}
                            type="button"
                            aria-pressed={cacheMode === mode}
                            className={
                              'rounded-full border px-3 py-1 text-xs font-medium ' +
                              (cacheMode === mode
                                ? 'border-ink bg-ink text-paper'
                                : 'border-line text-mute')
                            }
                            onClick={() => setCacheMode(mode)}
                          >
                            {mode === 'hot'
                              ? '热缓存 (hot)'
                              : '冷启动（不预热）'}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {!datasetReady && (
                    <p role="alert" className="text-sm text-mute">
                      缺少匹配的造数摘要，请先核对 Seed 数据和大 V
                      阈值。
                    </p>
                  )}
                  <div className="flex flex-wrap gap-2 pt-1">
                    <button
                      type="submit"
                      className="btn inline-flex items-center gap-1.5 disabled:opacity-40"
                      disabled={!canRun}
                    >
                      <Play size={15} aria-hidden />
                      {runMut.isPending ? '启动中…' : '启动 k6 压测'}
                    </button>
                    {running && (
                      <button
                        type="button"
                        className="btn-quiet inline-flex items-center gap-1.5 text-red-700 dark:text-red-300"
                        disabled={cancelMut.isPending}
                        onClick={() => cancelMut.mutate(task.id)}
                      >
                        <Square size={14} aria-hidden />
                        中止任务
                      </button>
                    )}
                    {task?.kind === 'bench' &&
                      task.report_id &&
                      !running && (
                        <button
                          type="button"
                          className="btn-quiet border border-line"
                          onClick={() => {
                            setSelectedReport(task.report_id!)
                            if (status?.enabled)
                              void reportsQuery.refetch()
                          }}
                        >
                          查看本次报告
                        </button>
                      )}
                  </div>
                </form>
              )}
            </section>
          </div>

          {task && task.kind === 'bench' && (
            <TaskLogPanel
              task={task}
              heading="实时输出"
              placeholder="等待 k6 输出…"
            />
          )}

          <section className="overflow-hidden rounded-2xl border border-line">
            <div className="flex items-center justify-between border-b border-line px-4 py-3">
              <h2 className="flex items-center gap-1.5 text-sm font-semibold">
                <FileText size={16} aria-hidden />
                历史中文压测报告（{reports.length}）
              </h2>
            </div>
            {reportsQuery.isError ? (
              <Failed
                error={reportsQuery.error}
                retry={reportsQuery.refetch}
              />
            ) : reports.length === 0 ? (
              <p className="px-4 py-8 text-center text-sm text-mute">
                暂无压测报告，运行任一场景后将自动保存在此。
              </p>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-sm">
                  <thead className="border-b border-line text-xs text-mute">
                    <tr>
                      <th className="px-4 py-2.5">场景</th>
                      <th className="px-4 py-2.5">规模 / 模式</th>
                      <th className="px-4 py-2.5 text-right">请求数</th>
                      <th className="px-4 py-2.5 text-right">
                        成功吞吐
                      </th>
                      <th className="px-4 py-2.5 text-right">成功率</th>
                      <th className="px-4 py-2.5 text-right">
                        P50 / P95 / P99
                      </th>
                      <th className="px-4 py-2.5 text-right">
                        429 / 5xx
                      </th>
                      <th className="px-4 py-2.5 text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {reports.map((r) => (
                      <tr key={r.id} className="hover:bg-hover/40">
                        <td className="px-4 py-2.5">
                          <p className="font-medium">
                            {r.scenario} · {r.title}
                          </p>
                          <p className="text-xs text-mute">
                            {r.timestamp
                              ? new Date(r.timestamp).toLocaleString(
                                  'zh-CN',
                                )
                              : r.id}
                          </p>
                        </td>
                        <td className="px-4 py-2.5 text-xs text-mute">
                          {r.scale || '--'} / {r.mode}
                        </td>
                        <td className="px-4 py-2.5 text-right tabular-nums">
                          {r.requests}
                        </td>
                        <td className="px-4 py-2.5 text-right tabular-nums">
                          {r.success_rps.toFixed(1)} req/s
                        </td>
                        <td className="px-4 py-2.5 text-right tabular-nums">
                          {r.success_rate_pct.toFixed(2)}%
                        </td>
                        <td className="px-4 py-2.5 text-right text-xs tabular-nums">
                          {fmtMs(r.p50_ms)} / {fmtMs(r.p95_ms)} /{' '}
                          {fmtMs(r.p99_ms)}
                        </td>
                        <td className="px-4 py-2.5 text-right text-xs tabular-nums">
                          {r.rate_limited} / {r.server_errors}
                        </td>
                        <td className="px-4 py-2.5 text-right">
                          <button
                            type="button"
                            className="btn-quiet text-xs text-accent-ink"
                            onClick={() => setSelectedReport(r.id)}
                          >
                            查看详情
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          {selectedReport && (
            <section className="overflow-hidden rounded-2xl border border-line">
              <div className="flex items-center justify-between border-b border-line px-4 py-3">
                <h3 className="text-sm font-semibold">
                  报告详情：{selectedReport}
                </h3>
                <button
                  type="button"
                  className="btn-quiet text-xs"
                  onClick={() => setSelectedReport(null)}
                >
                  收起
                </button>
              </div>
              {detailQuery.isPending ? (
                <Skeletons />
              ) : detailQuery.isError ? (
                <Failed
                  error={detailQuery.error}
                  retry={detailQuery.refetch}
                />
              ) : (
                <div className="space-y-4 p-4">
                  {detailQuery.data.data?.check_details &&
                    detailQuery.data.data.check_details.length > 0 && (
                      <div className="overflow-x-auto">
                        <table className="w-full text-left text-xs">
                          <thead className="border-b border-line text-mute">
                            <tr>
                              <th className="py-1.5 pr-4">
                                中文业务断言
                              </th>
                              <th className="py-1.5 px-2 text-right">
                                通过
                              </th>
                              <th className="py-1.5 px-2 text-right">
                                失败
                              </th>
                              <th className="py-1.5 pl-2 text-right">
                                通过率
                              </th>
                            </tr>
                          </thead>
                          <tbody className="divide-y divide-line">
                            {detailQuery.data.data.check_details.map(
                              (c) => (
                                <tr key={c.name}>
                                  <td className="py-1.5 pr-4">
                                    {c.name}
                                  </td>
                                  <td className="py-1.5 px-2 text-right tabular-nums">
                                    {c.passes}
                                  </td>
                                  <td className="py-1.5 px-2 text-right tabular-nums">
                                    {c.fails}
                                  </td>
                                  <td className="py-1.5 pl-2 text-right tabular-nums">
                                    {c.rate.toFixed(2)}%
                                  </td>
                                </tr>
                              ),
                            )}
                          </tbody>
                        </table>
                      </div>
                    )}
                  {detailQuery.data.markdown && (
                    <pre className="max-h-96 overflow-auto rounded-xl bg-hover/50 p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap">
                      {detailQuery.data.markdown}
                    </pre>
                  )}
                </div>
              )}
            </section>
          )}
        </>
      )}
    </div>
  )
}
