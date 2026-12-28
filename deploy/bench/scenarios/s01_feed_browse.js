// S01：普通用户浏览关注流（基础读取性能 + 排序/去重/翻页一致性校验）
import http from 'k6/http';
import {
  BASE_URL,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  parseJSONSafe,
  randomRegularUser,
  recordResult,
  validateFeedPage,
  validatePaginationPair,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('browseFeed');

export const options = {
  scenarios,
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function browseFeed() {
  const uid = randomRegularUser();
  const headers = authHeaders(uid);
  const res = http.get(`${BASE_URL}/feed`, {
    headers,
    timeout: TIMEOUT,
    tags: { name: '关注流首页' },
  });

  const body = parseJSONSafe(res);
  const v1 = validateFeedPage(body, false);
  recordResult(res, {
    '关注流返回 200': (r) => r.status === 200,
    '关注流非空且 ID 严格降序无重复': () => v1.ok,
  });

  // 约 20% 概率沿游标翻第二页，验证无重复、无乱序。
  if (res.status === 200 && v1.ok && body.next_cursor && Math.random() < 0.2) {
    const res2 = http.get(`${BASE_URL}/feed?cursor=${body.next_cursor}`, {
      headers,
      timeout: TIMEOUT,
      tags: { name: '关注流翻页' },
    });
    const body2 = parseJSONSafe(res2);
    const v2 = validatePaginationPair(v1.posts, body2);
    recordResult(res2, {
      '关注流翻页返回 200': (r) => r.status === 200,
      '关注流翻页衔接无重复无乱序': () => v2.ok,
    });
  }
}

export const handleSummary = makeSummaryHandler({
  id: 'S01',
  name: '普通用户浏览关注流',
  title: 'Feed 关注流压测报告',
  goal: '验证普通用户关注流基础读取性能及分页顺序一致性',
  cacheState: '自然混合（mixed）',
  ...meta,
});
