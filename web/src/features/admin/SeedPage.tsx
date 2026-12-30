import {
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import {
  AlertTriangle,
  Database,
  Play,
  RefreshCw,
  Square,
} from 'lucide-react'
import { useState } from 'react'
import { Failed, Notice, Skeletons } from '../../components/ui/Notice'
import { useSession } from '../../lib/api'
import { errorText } from '../../lib/messages'
import { toast } from '../../lib/toast'
import { TaskLogPanel } from './AdminShell'
import {
  cancelOpsTask,
  estimateSeed,
  fetchOpsStatus,
  runSeed,
  type SeedParams,
} from './opsApi'

const presets = [
  {
    id: 'small',
    label: 'Small（1,000 用户 / 2 万帖）',
    desc: '首次建站演示与快速验证',
  },
  {
    id: 'medium',
    label: 'Medium（10,000 用户 / 20 万帖）',
    desc: '日常容量基准与优化对比',
  },
  {
    id: 'large',
    label: 'Large（100,000 用户 / 200 万帖）',
    desc: '大规模高负载压测',
  },
  {
    id: 'custom',
    label: '自定义规模',
    desc: '按 1,000～100,000 自定义账号数',
  },
] as const

function validInteger(value: string, min: number, max: number) {
  const n = Number(value)
  return value !== '' && Number.isSafeInteger(n) && n >= min && n <= max
}

export function SeedPage() {
  const client = useQueryClient()
  const session = useSession()
  const [preset, setPreset] =
    useState<(typeof presets)[number]['id']>('small')
  const [customUsers, setCustomUsers] = useState('2000')
  const [seedVal, setSeedVal] = useState('1')
  const [mediaImages, setMediaImages] = useState('6')
  const [mediaVideos, setMediaVideos] = useState('0')
  const [skipRedis, setSkipRedis] = useState(false)
  const [confirm, setConfirm] = useState('')
  const statusQuery = useQuery({
    queryKey: ['admin', 'ops', 'status', session?.handle],
    queryFn: ({ signal }) => fetchOpsStatus(signal),
    retry: false,
    staleTime: 0,
    refetchInterval: (q) =>
      q.state.data?.current_task?.status === 'running' ? 1500 : false,
  })

  const params: SeedParams = {
    seed: Number(seedVal),
    media_images: Number(mediaImages),
    media_videos: Number(mediaVideos),
    skip_redis: skipRedis,
    ...(preset === 'custom'
      ? { users: Number(customUsers) }
      : { scale: preset }),
  }
  const paramsValid =
    (preset !== 'custom' || validInteger(customUsers, 1000, 100000)) &&
    validInteger(seedVal, 1, Number.MAX_SAFE_INTEGER) &&
    validInteger(mediaImages, 0, 20) &&
    validInteger(mediaVideos, 0, 10)

  // 预估只属于发起请求时的参数，修改规模后旧请求即使晚返回也不能覆盖新值。
  const estimateMut = useMutation({
    mutationFn: estimateSeed,
    onError: (err) => {
      toast(errorText(err, '预估失败，请检查参数。'))
    },
  })
  const estimate =
    paramsValid &&
    JSON.stringify(estimateMut.variables) === JSON.stringify(params)
      ? estimateMut.data
      : undefined

  const runMut = useMutation({
    mutationFn: () => runSeed({ ...params, confirm: confirm.trim() }),
    onSuccess: () => {
      toast('已启动中文 Seed 造数任务')
      setConfirm('')
      void client.invalidateQueries({
        queryKey: ['admin', 'ops', 'status'],
      })
    },
    onError: (err) => {
      toast(errorText(err, '启动造数失败，请稍后重试。'))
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
  const canSubmit =
    status?.enabled === true &&
    paramsValid &&
    !running &&
    !runMut.isPending &&
    status.target_db === 'feed_bench' &&
    confirm.trim() === status?.target_db

  return (
    <div className="space-y-6 px-4 py-6 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold">
            <Database size={20} aria-hidden />
            Seed 中文社区数据生成
          </h1>
          <p className="mt-1 text-sm text-mute">
            一键生成逼真的中文用户、大 V
            关注网、动态、媒体附件、评论、点赞、通知、私信与 Redis
            预热数据。
          </p>
        </div>
        <button
          type="button"
          className="btn-quiet inline-flex items-center gap-1.5"
          disabled={statusQuery.isFetching}
          onClick={() => void statusQuery.refetch()}
        >
          <RefreshCw
            size={15}
            className={
              statusQuery.isFetching ? 'motion-safe:animate-spin' : ''
            }
          />
          刷新状态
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
              <p className="text-xs text-mute">当前目标数据库</p>
              <p className="mt-1 font-semibold">
                {status.target_label}
              </p>
              <p className="mt-1 text-xs text-mute">
                库名标识：<code>{status.target_db || '--'}</code>
              </p>
            </div>
            <div className="rounded-2xl border border-line p-4">
              <p className="text-xs text-mute">运维执行开关</p>
              <p className="mt-1 font-semibold">
                {status.enabled
                  ? '已开启（OPS_TOOLS_ENABLED=true）'
                  : '已锁定（只读）'}
              </p>
              <p className="mt-1 text-xs text-mute">
                生产稳定后将开关设为 false 即可锁定造数与压测入口
              </p>
            </div>
            <div className="rounded-2xl border border-line p-4">
              <p className="text-xs text-mute">执行器任务状态</p>
              <p className="mt-1 font-semibold">
                {running
                  ? `运行中：${task?.title}`
                  : '空闲，可执行新任务'}
              </p>
              <p className="mt-1 text-xs text-mute">
                全局单任务互斥保护，避免并发打满服务器资源
              </p>
            </div>
          </section>

          <div className="grid gap-6 lg:grid-cols-2">
            <section
              className="space-y-4 rounded-2xl border border-line p-5"
              onChange={() => setConfirm('')}
            >
              <h2 className="text-base font-semibold">
                1. 造数规模与参数
              </h2>
              <div className="grid gap-2 sm:grid-cols-2">
                {presets.map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    aria-pressed={preset === p.id}
                    className={
                      'rounded-xl border p-3 text-left transition ' +
                      (preset === p.id
                        ? 'border-ink bg-hover'
                        : 'border-line hover:bg-hover/60')
                    }
                    onClick={() => {
                      setPreset(p.id)
                      setConfirm('')
                    }}
                  >
                    <p className="text-sm font-medium">{p.label}</p>
                    <p className="mt-0.5 text-xs text-mute">{p.desc}</p>
                  </button>
                ))}
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                {preset === 'custom' && (
                  <label className="block text-sm">
                    自定义用户数（1000～100000）
                    <input
                      className="field mt-1"
                      type="number"
                      min={1000}
                      max={100000}
                      value={customUsers}
                      onChange={(e) => setCustomUsers(e.target.value)}
                    />
                  </label>
                )}
                <label className="block text-sm">
                  随机种子（可复现）
                  <input
                    className="field mt-1"
                    type="number"
                    min={1}
                    value={seedVal}
                    onChange={(e) => setSeedVal(e.target.value)}
                  />
                </label>
                <label className="block text-sm">
                  大 V 阈值（与压测 API 同步）
                  <input
                    className="field mt-1"
                    readOnly
                    value={status.big_threshold ?? '未配置'}
                  />
                </label>
                <label className="block text-sm">
                  真实图片贴数（0～20）
                  <input
                    className="field mt-1"
                    type="number"
                    min={0}
                    max={20}
                    value={mediaImages}
                    onChange={(e) => setMediaImages(e.target.value)}
                  />
                </label>
                <label className="block text-sm">
                  真实视频贴数（0～10）
                  <input
                    className="field mt-1"
                    type="number"
                    min={0}
                    max={10}
                    value={mediaVideos}
                    onChange={(e) => setMediaVideos(e.target.value)}
                  />
                </label>
              </div>

              <label className="inline-flex cursor-pointer items-center gap-2 text-sm">
                <input
                  type="checkbox"
                  checked={skipRedis}
                  onChange={(e) => setSkipRedis(e.target.checked)}
                />
                跳过已读记录与热榜预热（仍清理隔离库旧缓存）
              </label>

              {!paramsValid && (
                <p
                  role="alert"
                  className="text-sm text-red-700 dark:text-red-300"
                >
                  请填写范围内的整数，随机种子须为正安全整数。
                </p>
              )}
              <div className="flex flex-wrap gap-2 pt-1">
                <button
                  type="button"
                  className="btn-quiet border border-line"
                  disabled={
                    !status.enabled ||
                    !paramsValid ||
                    estimateMut.isPending
                  }
                  onClick={() => estimateMut.mutate(params)}
                >
                  {estimateMut.isPending
                    ? '预估中…'
                    : '预估资源占用（只读）'}
                </button>
              </div>

              {estimate && (
                <div className="rounded-xl bg-hover p-4 text-sm">
                  <p className="font-medium">
                    资源预估（{estimate.scale} ·{' '}
                    {estimate.users.toLocaleString()} 用户）
                  </p>
                  <dl className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1 text-xs">
                    <dt className="text-mute">预计帖子数</dt>
                    <dd className="tabular-nums">
                      {estimate.posts.toLocaleString()}
                    </dd>
                    <dt className="text-mute">预计关注关系</dt>
                    <dd className="tabular-nums">
                      {estimate.follows.toLocaleString()}
                    </dd>
                    <dt className="text-mute">点赞 / 评论 / 私信</dt>
                    <dd className="tabular-nums">
                      {estimate.likes.toLocaleString()} /{' '}
                      {estimate.comments.toLocaleString()} /{' '}
                      {estimate.direct_messages.toLocaleString()}
                    </dd>
                    <dt className="text-mute">PostgreSQL 磁盘占用</dt>
                    <dd className="tabular-nums">
                      约 {estimate.est_disk_mb.toFixed(1)} MiB
                    </dd>
                    <dt className="text-mute">
                      Go 峰值内存 / 预计耗时
                    </dt>
                    <dd className="tabular-nums">
                      {estimate.est_ram_mb.toFixed(1)} MiB /{' '}
                      {estimate.est_duration_sec.toFixed(1)}s
                    </dd>
                  </dl>
                </div>
              )}
            </section>

            <section className="space-y-4 rounded-2xl border border-line p-5">
              <h2 className="flex items-center gap-2 text-base font-semibold">
                <AlertTriangle
                  size={17}
                  className="text-amber-600 dark:text-amber-400"
                />
                2. 确认重置并执行造数
              </h2>
              <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-3.5 text-sm">
                <p className="font-medium">高危操作说明</p>
                <ul className="mt-1 list-disc space-y-1 pl-5 text-xs text-mute">
                  <li>
                    执行后会清空目标库 <code>{status.target_db}</code>{' '}
                    的全部帖子、评论、点赞、关注、私信与普通用户表，并重建中文社区数据。
                  </li>
                  <li>仅重置隔离压测环境，业务账号和内容保持不变。</li>
                  <li>
                    造数完成后会自动为压测账号签发短效令牌，可直接前往「k6
                    压测」页面发起压测。
                  </li>
                </ul>
              </div>

              {!status.enabled ? (
                <Notice title="当前环境已关闭 Seed 运维开关">
                  <p>请先连接隔离压测环境 feed_bench。</p>
                </Notice>
              ) : (
                <form
                  className="space-y-3"
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (canSubmit) runMut.mutate()
                  }}
                >
                  <label className="block text-sm">
                    请输入目标数据库名{' '}
                    <code className="rounded bg-hover px-1.5 py-0.5 font-semibold">
                      {status.target_db}
                    </code>{' '}
                    以确认重置
                    <input
                      className="field mt-1"
                      placeholder={`输入 ${status.target_db}`}
                      value={confirm}
                      onChange={(e) => setConfirm(e.target.value)}
                    />
                  </label>
                  <div className="flex flex-wrap gap-2">
                    <button
                      type="submit"
                      className="btn inline-flex items-center gap-1.5 disabled:opacity-40"
                      disabled={!canSubmit}
                    >
                      <Play size={15} aria-hidden />
                      {runMut.isPending ? '提交中…' : '开始 Seed 造数'}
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
                  </div>
                </form>
              )}

              {status.latest_seed && (
                <div className="rounded-xl border border-line p-4 text-sm">
                  <p className="font-semibold">
                    最近一次造数摘要（{status.latest_seed.scale} · 耗时{' '}
                    {status.latest_seed.elapsed_seconds.toFixed(2)}s）
                  </p>
                  <dl className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1 text-xs">
                    <dt className="text-mute">用户 / 大 V</dt>
                    <dd className="tabular-nums">
                      {status.latest_seed.users.toLocaleString()} /{' '}
                      {status.latest_seed.celebrities_count}（阈值{' '}
                      {status.latest_seed.big_threshold}）
                    </dd>
                    <dt className="text-mute">帖子 / 关注</dt>
                    <dd className="tabular-nums">
                      {status.latest_seed.total_posts.toLocaleString()}{' '}
                      / {status.latest_seed.follows.toLocaleString()}
                    </dd>
                    <dt className="text-mute">点赞 / 评论 / 私信</dt>
                    <dd className="tabular-nums">
                      {status.latest_seed.likes.toLocaleString()} /{' '}
                      {status.latest_seed.comments.toLocaleString()} /{' '}
                      {status.latest_seed.direct_messages?.total.toLocaleString() ??
                        0}
                    </dd>
                    <dt className="text-mute">Redis 预热</dt>
                    <dd className="tabular-nums">
                      {status.latest_seed.redis?.enabled
                        ? `已读 ${status.latest_seed.redis.seen_entries.toLocaleString()} 条 · 热榜 ${status.latest_seed.redis.hot_posts}`
                        : '已跳过'}
                    </dd>
                    {status.latest_seed.storage &&
                      status.latest_seed.storage.database_bytes > 0 && (
                        <>
                          <dt className="text-mute">数据库体积</dt>
                          <dd className="tabular-nums">
                            {(
                              status.latest_seed.storage
                                .database_bytes /
                              (1024 * 1024)
                            ).toFixed(2)}{' '}
                            MiB
                          </dd>
                        </>
                      )}
                  </dl>
                </div>
              )}
            </section>
          </div>

          {task && task.kind === 'seed' && (
            <TaskLogPanel
              task={task}
              heading="任务日志"
              placeholder="等待输出…"
            />
          )}
        </>
      )}
    </div>
  )
}
