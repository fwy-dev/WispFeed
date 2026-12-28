// S05：大 V 发帖后粉丝集中访问（热点读取吞吐 + 大 V 发帖幂等 + 粉丝可见延迟测量）
import http from 'k6/http';
import { check, sleep } from 'k6';
import exec from 'k6/execution';
import {
  BASE_URL,
  RUN_ID,
  TIMEOUT,
  authHeaders,
  bizValidationFailed,
  buildRateScenarios,
  jsonHeaders,
  parseJSONSafe,
  pickChinesePost,
  postVisibilityMs,
  roleIDs,
  recordResult,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('fansRush');
const fans = roleIDs('fans');
const probeIntervalSec = Math.max(2, Number(__ENV.BENCH_PUBLISH_INTERVAL || 3));
const probeIterations = Math.max(1, Math.floor(meta.durationSec / probeIntervalSec));
const safeRunTag = RUN_ID.replace(/[^a-zA-Z0-9_-]/g, '').slice(-24);

// 并发运行粉丝集中读取与大 V 定时发帖可见性探针
scenarios.celebrity_probe = {
  executor: 'per-vu-iterations',
  exec: 'publishAndProbe',
  vus: 1,
  iterations: probeIterations,
  startTime: meta.warmupSec > 0 ? `${meta.warmupSec}s` : '1s',
  maxDuration: `${Math.max(15, meta.durationSec + 10)}s`,
  tags: { phase: 'steady', name: '大V发帖与可见性探针' },
};

export const options = {
  scenarios,
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

// 粉丝集中读取大 V 主页与自身关注流
export function fansRush() {
  const fanId = fans[Math.floor(Math.random() * fans.length)];
  if (Math.random() < 0.6) {
    const res = http.get(`${BASE_URL}/users/user1/posts`, {
      headers: authHeaders(fanId),
      timeout: TIMEOUT,
      tags: { name: '热点大V主页' },
    });
    const body = parseJSONSafe(res);
    const valid = validateFeedPage(body, false);
    recordResult(res, {
      '大 V 主页返回 200': (r) => r.status === 200,
      '大 V 主页帖子非空且降序无重复': () => valid.ok,
    });
  } else {
    const res = http.get(`${BASE_URL}/feed`, {
      headers: authHeaders(fanId),
      timeout: TIMEOUT,
      tags: { name: '粉丝关注流' },
    });
    const body = parseJSONSafe(res);
    const valid = validateFeedPage(body, false);
    recordResult(res, {
      '粉丝关注流返回 200': (r) => r.status === 200,
      '粉丝关注流非空且降序无重复': () => valid.ok,
    });
  }
}

// 大 V user1 发布中文动态并由确定已关注 user1 的粉丝（user2）测量可见延迟
export function publishAndProbe() {
  const iter = exec.scenario.iterationInTest;
  const reqId = `s05_${safeRunTag}_${iter}`.slice(0, 64);
  const payload = JSON.stringify({
    body: pickChinesePost(iter, `大V热点#${iter}`),
    client_request_id: reqId,
  });

  const t0 = Date.now();
  const created = http.post(`${BASE_URL}/posts`, payload, {
    headers: jsonHeaders(1),
    timeout: TIMEOUT,
    tags: { name: '大V发帖' },
  });
  const createdBody = parseJSONSafe(created);
  const postId = createdBody && createdBody.id;

  recordResult(created, {
    '大 V 发帖返回 201': (r) => r.status === 201,
    '大 V 发帖返回有效帖子 ID': () => typeof postId === 'number' && postId > 0,
  });

  if (created.status === 201 && postId) {
    // 幂等重放校验：相同 client_request_id 重试应返回 200 且帖子 ID 不变
    const replay = http.post(`${BASE_URL}/posts`, payload, {
      headers: jsonHeaders(1),
      timeout: TIMEOUT,
      tags: { name: '大V发帖幂等重试' },
    });
    const replayBody = parseJSONSafe(replay);
    recordResult(replay, {
      '大 V 发帖幂等重试返回 200 且不重复创建': (r) =>
        r.status === 200 && replayBody && replayBody.id === postId,
    });

    // 由确定关注 user1 的粉丝 user2 轮询 /feed 测量新帖可见延迟
    let seen = false;
    const deadline = Date.now() + 5000;
    while (Date.now() < deadline) {
      const poll = http.get(`${BASE_URL}/feed`, {
        headers: authHeaders(2),
        timeout: TIMEOUT,
        tags: { name: '粉丝可见性轮询' },
      });
      const pollBody = parseJSONSafe(poll);
      if (poll.status === 200 && pollBody && Array.isArray(pollBody.posts)) {
        if (pollBody.posts.some((p) => p.id === postId)) {
          postVisibilityMs.add(Date.now() - t0);
          seen = true;
          break;
        }
      }
      sleep(0.05);
    }
    const visibleOK = check(seen, {
      '大 V 发帖后 5 秒内对粉丝可见': (ok) => ok === true,
    });
    if (!visibleOK) {
      bizValidationFailed.add(1);
    }
  }

  const remain = Math.max(0.2, probeIntervalSec - (Date.now() - t0) / 1000);
  if (iter + 1 < probeIterations) {
    sleep(remain);
  }
}

export const handleSummary = makeSummaryHandler({
  id: 'S05',
  name: '大 V 发帖后粉丝集中访问',
  title: '大 V 热点爆发压测报告',
  goal: '验证大 V 发帖后的热点读取性能、幂等保护与粉丝可见延迟',
  cacheState: '热点混合（含大 V 发帖失效与增量更新）',
  ...meta,
});
