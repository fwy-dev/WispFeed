// S07：热门帖子集中点赞（高并发单帖行锁竞争 + like_deltas 异步增量合并一致性校验）
import http from 'k6/http';
import exec from 'k6/execution';
import {
  BASE_URL,
  REGULAR_USER_COUNT,
  REGULAR_USER_START,
  RUN_ID,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  jsonHeaders,
  parseJSONSafe,
  recordResult,
  isWarmup,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('likeHotPost');
const explicitPost = Number(__ENV.BENCH_TARGET_POST || 0);
const safeRunTag = RUN_ID.replace(/[^a-zA-Z0-9_-]/g, '').slice(-24);

export const options = {
  scenarios,
  setupTimeout: '30s',
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function setup() {
  if (explicitPost > 0) {
    return { targetPostId: explicitPost };
  }
  // 默认由 user1 现发一条全新中文热帖，起始赞数为 0，便于压测结束后精确对账。
  const payload = JSON.stringify({
    body: `傍晚操场的晚霞特别漂亮，欢迎打卡点赞测试 [${safeRunTag}]`,
    client_request_id: `s07_setup_${safeRunTag}`.slice(0, 64),
  });
  const res = http.post(`${BASE_URL}/posts`, payload, {
    headers: jsonHeaders(1),
    timeout: TIMEOUT,
    tags: { phase: 'setup', name: '创建点赞目标热帖' },
  });
  const body = parseJSONSafe(res);
  if ((res.status !== 201 && res.status !== 200) || !body || !body.id) {
    throw new Error(`创建 S07 目标热帖失败: status=${res.status} body=${res.body}`);
  }
  return { targetPostId: body.id };
}

export function likeHotPost(data) {
  const seq = exec.scenario.iterationInTest + (isWarmup() ? 0 : Math.ceil(meta.rate * meta.warmupSec) + (meta.warmupSec > 0 ? 1 : 0));
  const uid = REGULAR_USER_START + (seq % REGULAR_USER_COUNT);
  const round = Math.floor(seq / REGULAR_USER_COUNT);

  // 第 1 轮互不重复用户集中点赞；若压测迭代超过用户总数，交替执行取消赞与重新点赞模拟高频竞争。
  const isUnlike = round > 0 && round % 2 === 1;
  const url = `${BASE_URL}/posts/${data.targetPostId}/like`;
  const res = isUnlike
    ? http.del(url, null, {
        headers: authHeaders(uid),
        timeout: TIMEOUT,
        tags: { name: '热帖取消赞' },
      })
    : http.post(url, null, {
        headers: authHeaders(uid),
        timeout: TIMEOUT,
        tags: { name: '热帖集中点赞' },
      });

  recordResult(res, {
    '点赞操作返回 204': (r) => r.status === 204,
  });
}

export const handleSummary = makeSummaryHandler({
  id: 'S07',
  name: '热门帖子集中点赞',
  title: '热点点赞并发压测报告',
  goal: '验证单帖集中点赞的行锁竞争、幂等去重与 like_deltas 最终一致性',
  cacheState: '写热点（触发 like_deltas 增量合并）',
  ...meta,
});
