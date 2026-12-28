// S02：Feed 冷缓存访问（清除时间线与作者缓存后顺序访问互不重复的普通读者，专门测量缓存重建与数据库回源）
import http from 'k6/http';
import exec from 'k6/execution';
import {
  BASE_URL,
  REGULAR_USER_COUNT,
  REGULAR_USER_START,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  parseJSONSafe,
  recordResult,
  isWarmup,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('coldFeed');

if (Math.ceil(meta.rate * meta.warmupSec) + Math.ceil(meta.rate * meta.durationSec) + 2 > REGULAR_USER_COUNT) {
  throw new Error('冷读账号不足，请降低速率、缩短时长或扩大数据集。');
}

export const options = {
  scenarios,
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function coldFeed() {
  // 按全局递增序号分配不重复的普通读者，确保每次访问都触发时间线冷缓存重建。
  const seq = exec.scenario.iterationInTest + (isWarmup() ? 0 : Math.ceil(meta.rate * meta.warmupSec) + (meta.warmupSec > 0 ? 1 : 0));
  const uid = REGULAR_USER_START + (seq % REGULAR_USER_COUNT);
  const res = http.get(`${BASE_URL}/feed`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '关注流冷读' },
  });

  const body = parseJSONSafe(res);
  const valid = validateFeedPage(body, false);
  recordResult(res, {
    '冷缓存关注流返回 200': (r) => r.status === 200,
    '冷缓存返回非空且严格降序无重复': () => valid.ok,
  });
}

export const handleSummary = makeSummaryHandler({
  id: 'S02',
  name: 'Feed 冷缓存访问',
  title: 'Feed 冷缓存压测报告',
  goal: '验证时间线冷启动重建与 PostgreSQL 回源性能',
  cacheState: '冷缓存（cold）',
  ...meta,
});
