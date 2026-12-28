// S03：Feed 热缓存访问（setup 预热固定活跃读者时间线与实体缓存，稳态阶段纯粹测量多级缓存命中收益）
import http from 'k6/http';
import {
  BASE_URL,
  REGULAR_USER_COUNT,
  REGULAR_USER_START,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  parseJSONSafe,
  recordResult,
  warmFeed,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const HOT_POOL_SIZE = Math.min(Number(__ENV.BENCH_HOT_USERS || 120), REGULAR_USER_COUNT);
const { scenarios, meta } = buildRateScenarios('hotFeed');

export const options = {
  scenarios,
  setupTimeout: '120s',
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function setup() {
  // 预先为热点读者集合建好 timeline:<uid> 及关联实体/作者缓存，不计入正式 biz_* 统计。
  for (let i = 0; i < HOT_POOL_SIZE; i++) {
    const uid = REGULAR_USER_START + i;
    warmFeed(uid);
  }
  return { poolSize: HOT_POOL_SIZE };
}

export function hotFeed(data) {
  const uid = REGULAR_USER_START + Math.floor(Math.random() * data.poolSize);
  const res = http.get(`${BASE_URL}/feed`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '关注流热读' },
  });

  const body = parseJSONSafe(res);
  const valid = validateFeedPage(body, false);
  recordResult(res, {
    '热缓存关注流返回 200': (r) => r.status === 200,
    '热缓存返回非空且严格降序无重复': () => valid.ok,
  });
}

export const handleSummary = makeSummaryHandler({
  id: 'S03',
  name: 'Feed 热缓存访问',
  title: 'Feed 热缓存压测报告',
  goal: '验证时间线 ZSET 与 L1/L2 实体多级缓存命中收益',
  cacheState: `热缓存（hot，${HOT_POOL_SIZE} 位已预热读者）`,
  ...meta,
});
