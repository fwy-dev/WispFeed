// S04：不同大 V 关注数量（0 / 1 / 4 / 16 / 64 / 65 位大 V 路径对照，验证推拉混合策略与 64 上限阈值）
import http from 'k6/http';
import exec from 'k6/execution';
import { Trend } from 'k6/metrics';
import {
  BASE_URL,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  getProbeUsers,
  parseJSONSafe,
  recordResult,
  warmFeed,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const CACHE_MODE = (__ENV.BENCH_CACHE_MODE || 'hot').toLowerCase();
const probes = getProbeUsers();

// 为 6 个大 V 关注档位分别建独立延迟趋势指标，报告中直接输出横向对比。
const groupTrends = {
  0: new Trend('celeb_0_ms', true),
  1: new Trend('celeb_1_ms', true),
  4: new Trend('celeb_4_ms', true),
  16: new Trend('celeb_16_ms', true),
  64: new Trend('celeb_64_ms', true),
  65: new Trend('celeb_65_ms', true),
};

const { scenarios, meta } = buildRateScenarios('probeCelebrityPaths');

if (CACHE_MODE === 'cold' && meta.warmupSec > 0) {
  throw new Error('S04 冷启动会重复访问同一批探针，请设置 BENCH_WARMUP=0s');
}

export const options = {
  scenarios,
  setupTimeout: '120s',
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function setup() {
  if (CACHE_MODE === 'hot') {
    // 热态测试前逐一预热 6 个路径账号；64 位大 V 每次冷读重建 1 位，预热 66 轮可确保全部 64 位大 V 作者缓存热态。
    const probe64 = probes.find((p) => p.targetCelebrities === 64);
    for (const p of probes) {
      warmFeed(p.userId);
    }
    if (probe64) {
      for (let i = 0; i < 66; i++) {
        warmFeed(probe64.userId);
      }
    }
  }
  return { probes };
}

export function probeCelebrityPaths(data) {
  const idx = exec.scenario.iterationInTest % data.probes.length;
  const target = data.probes[idx];
  const groupTag = String(target.targetCelebrities);

  const res = http.get(`${BASE_URL}/feed`, {
    headers: authHeaders(target.userId),
    timeout: TIMEOUT,
    tags: { name: `关注${groupTag}位大V`, celeb_group: groupTag },
  });

  const body = parseJSONSafe(res);
  const valid = validateFeedPage(body, false);
  recordResult(
    res,
    {
      '路径账号关注流返回 200': (r) => r.status === 200,
      '路径账号帖子非空且严格降序无重复': () => valid.ok,
    },
    groupTrends[target.targetCelebrities]
  );
}

export const handleSummary = makeSummaryHandler({
  id: 'S04',
  name: '不同大 V 关注数量路径对比',
  title: '大 V 推拉混合路径压测报告',
  goal: '对比关注 0/1/4/16/64/65 位大 V 时的推拉混合策略与 64 阈值回退表现',
  cacheState: CACHE_MODE === 'cold' ? '冷启动后逐步回暖（cold）' : '热缓存（hot，已预热 64 位大 V 缓存）',
  extraTrends: [
    { label: '0 位大 V', metric: 'celeb_0_ms' },
    { label: '1 位大 V', metric: 'celeb_1_ms' },
    { label: '4 位大 V', metric: 'celeb_4_ms' },
    { label: '16 位大 V', metric: 'celeb_16_ms' },
    { label: '64 位大 V', metric: 'celeb_64_ms' },
    { label: '65 位大 V', metric: 'celeb_65_ms' },
  ],
  ...meta,
});
