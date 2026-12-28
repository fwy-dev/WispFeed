// S06：普通用户连续发帖（写入吞吐 + 发帖幂等去重 + 异步分发积压验证）
import http from 'k6/http';
import exec from 'k6/execution';
import {
  BASE_URL,
  RUN_ID,
  TIMEOUT,
  buildRateScenarios,
  jsonHeaders,
  parseJSONSafe,
  pickChinesePost,
  recordResult,
  requestKey,
  roleIDs,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('publishPosts');
const authors = roleIDs('authors');
const safeRunTag = RUN_ID.replace(/[^a-zA-Z0-9_-]/g, '').slice(-24);

export const options = {
  scenarios,
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function publishPosts() {
  const seq = exec.scenario.iterationInTest;
  const uid = authors[seq % authors.length];
  const reqId = requestKey('s06', safeRunTag, seq);
  const bodyText = pickChinesePost(seq, `压测#${seq}`);
  const payload = JSON.stringify({
    body: bodyText,
    client_request_id: reqId,
  });

  const res = http.post(`${BASE_URL}/posts`, payload, {
    headers: jsonHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '发布中文动态' },
  });
  const parsed = parseJSONSafe(res);
  const postId = parsed && parsed.id;

  recordResult(res, {
    '发帖返回 201': (r) => r.status === 201,
    '发帖返回有效帖子 ID 且正文匹配': () =>
      typeof postId === 'number' && postId > 0 && parsed.body === bodyText,
  });

  // 每 10 次发帖执行一次同 client_request_id 重试，验证服务端幂等不重复创建帖子。
  if (res.status === 201 && postId && seq % 10 === 0) {
    const replay = http.post(`${BASE_URL}/posts`, payload, {
      headers: jsonHeaders(uid),
      timeout: TIMEOUT,
      tags: { name: '发帖幂等重试' },
    });
    const replayBody = parseJSONSafe(replay);
    recordResult(replay, {
      '发帖幂等重试返回 200': (r) => r.status === 200,
      '发帖幂等重试返回相同帖子 ID': () => replayBody && replayBody.id === postId,
    });
  }
}

export const handleSummary = makeSummaryHandler({
  id: 'S06',
  name: '普通用户连续发帖',
  title: '中文发帖写入压测报告',
  goal: '验证中文动态写入吞吐、client_request_id 幂等保护与异步 fanout 分发',
  cacheState: '写入路径（触发异步 fanout）',
  ...meta,
});
