// S10：私信发送与未读查询（验证互关并发发送、client_id 幂等去重、非互关限发保护与会话/未读读性能）
import http from 'k6/http';
import exec from 'k6/execution';
import {
  BASE_URL,
  RUN_ID,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  getProbeUsers,
  jsonHeaders,
  parseJSONSafe,
  pickChineseDM,
  randomOnlineUser,
  recordResult,
  requestKey,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('directMessages');
const safeRunTag = RUN_ID.replace(/[^a-zA-Z0-9_-]/g, '').slice(-20);
const mutualPairs = [
  [1, 2],
  [2, 1],
  [1, 3],
  [3, 1],
  [2, 3],
  [3, 2],
];

export const options = {
  scenarios,
  setupTimeout: '30s',
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function setup() {
  // 选取 0 大 V 路径测试账号（固定不关注 user1，100% 非互关）先消耗 1 条陌生人发送额度，
  // 稳态阶段用于验证高并发下非互关单向限发保护（403 mutual_follow_required）不会失效。
  const probes = getProbeUsers();
  const strangerSender = probes[0].userId;
  const strangerRecipient = 1;
  const initRes = http.post(
    `${BASE_URL}/messages/${strangerRecipient}`,
    JSON.stringify({
      body: '你好，请问你分享的学习资料在哪里可以找到？',
      client_id: `s10_init_${safeRunTag}`.slice(0, 64),
    }),
    {
      headers: jsonHeaders(strangerSender),
      timeout: TIMEOUT,
      tags: { phase: 'setup', name: '初始化陌生人首条消息' },
    }
  );
  if (initRes.status !== 201 && initRes.status !== 200 && initRes.status !== 403) {
    throw new Error(`S10 初始化陌生人消息失败: status=${initRes.status} body=${initRes.body}`);
  }
  return { strangerSender, strangerRecipient };
}

export function directMessages(data) {
  const seq = exec.scenario.iterationInTest;
  const roll = Math.random() * 100;

  if (roll < 50) {
    // 1) 互关并发发送中文私信 + 20% 幂等重放校验
    const [sender, peer] = mutualPairs[seq % mutualPairs.length];
    const clientId = requestKey('s10', safeRunTag, seq);
    const payload = JSON.stringify({
      body: pickChineseDM(seq),
      client_id: clientId,
    });
    const res = http.post(`${BASE_URL}/messages/${peer}`, payload, {
      headers: jsonHeaders(sender),
      timeout: TIMEOUT,
      tags: { name: '互关发送私信' },
    });
    const body = parseJSONSafe(res);
    const msgId = body && body.id;
    recordResult(res, {
      '互关私信发送返回 201': (r) => r.status === 201,
      '互关私信返回有效消息 ID': () => typeof msgId === 'number' && msgId > 0,
    });

    if (res.status === 201 && msgId && seq % 5 === 0) {
      const replay = http.post(`${BASE_URL}/messages/${peer}`, payload, {
        headers: jsonHeaders(sender),
        timeout: TIMEOUT,
        tags: { name: '私信幂等重放' },
      });
      const replayBody = parseJSONSafe(replay);
      recordResult(replay, {
        '私信幂等重放返回 200': (r) => r.status === 200,
        '私信幂等重放返回相同消息 ID': () => replayBody && replayBody.id === msgId,
      });
    }
    return;
  }

  if (roll < 70) {
    // 2) 非互关陌生人超额发送拦截校验（必须返回 403 mutual_follow_required）
    const payload = JSON.stringify({
      body: `再次打扰，想补充请教一个问题 [${seq}]`,
      client_id: `s10_str_${safeRunTag}_${seq}`.slice(0, 64),
    });
    const res = http.post(`${BASE_URL}/messages/${data.strangerRecipient}`, payload, {
      headers: jsonHeaders(data.strangerSender),
      timeout: TIMEOUT,
      tags: { name: '陌生人超额拦截' },
    });
    const body = parseJSONSafe(res);
    recordResult(res, {
      '非互关超额私信被 403 拦截': (r) => r.status === 403,
      '返回 mutual_follow_required 错误码': () =>
        body !== null && String(body.error || '').includes('mutual_follow_required'),
    });
    return;
  }

  // 3) 私信会话列表与未读计数查询
  const uid = roll < 85 ? 1 : randomOnlineUser();
  if (Math.random() < 0.5) {
    const res = http.get(`${BASE_URL}/messages/unread`, {
      headers: authHeaders(uid),
      timeout: TIMEOUT,
      tags: { name: '私信未读计数' },
    });
    const body = parseJSONSafe(res);
    recordResult(res, {
      '私信未读查询返回 200': (r) => r.status === 200,
      '私信未读返回数值字段': () => body !== null && typeof body.unread === 'number',
    });
  } else {
    const res = http.get(`${BASE_URL}/messages`, {
      headers: authHeaders(uid),
      timeout: TIMEOUT,
      tags: { name: '私信会话列表' },
    });
    const body = parseJSONSafe(res);
    recordResult(res, {
      '私信会话列表返回 200': (r) => r.status === 200,
      '私信会话列表包含 conversations 数组': () => body !== null && Array.isArray(body.conversations),
    });
  }
}

export const handleSummary = makeSummaryHandler({
  id: 'S10',
  name: '私信发送与未读查询',
  title: '私信并发权限与幂等压测报告',
  goal: '验证互关并发私信、client_id 幂等去重、非互关单条限发保护及未读查询',
  cacheState: '主库强一致写入与聚合查询',
  ...meta,
});
