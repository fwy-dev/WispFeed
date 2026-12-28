// S08_LEGACY：保留历史 mix.js 流量配比（60/25/10/4/0.5/0.3/0.2）的现代对照场景，
// 消除 10 万用户 / 200 万帖子 / 2 万在线 / 2000 VU 硬编码，补齐业务校验与防失真中文报告。
import http from 'k6/http';
import exec from 'k6/execution';
import {
  BASE_URL,
  ONLINE_USER_COUNT,
  RUN_ID,
  TIMEOUT,
  TOTAL_POSTS,
  TOTAL_USERS,
  authHeaders,
  buildRateScenarios,
  jsonHeaders,
  parseJSONSafe,
  pickChinesePost,
  randomOnlineUser,
  recordResult,
  requestKey,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('legacyMix');
const safeRunTag = RUN_ID.replace(/[^a-zA-Z0-9_-]/g, '').slice(-20);

export const options = {
  scenarios,
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

function opFeed(uid) {
  const res = http.get(`${BASE_URL}/feed`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '关注流' },
  });
  const body = parseJSONSafe(res);
  const valid = validateFeedPage(body, false);
  recordResult(res, {
    '关注流返回 200': (r) => r.status === 200,
    '关注流非空且严格降序无重复': () => valid.ok,
  });
}

function opUnread(uid) {
  const res = http.get(`${BASE_URL}/notifications/unread`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '未读通知' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '未读计数返回 200': (r) => r.status === 200,
    '未读计数包含数值字段': () => body !== null && typeof body.unread === 'number',
  });
}

function opProfile(uid) {
  const target = randomOnlineUser();
  const res = http.get(`${BASE_URL}/users/user${target}/posts`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '用户帖子列表' },
  });
  const body = parseJSONSafe(res);
  const valid = validateFeedPage(body, true);
  recordResult(res, {
    '用户主页返回 200': (r) => r.status === 200,
    '用户主页列表结构有效': () => valid.ok,
  });
}

function opInbox(uid) {
  const res = http.get(`${BASE_URL}/notifications`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '通知列表' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '通知列表返回 200': (r) => r.status === 200,
    '通知列表为数组': () => body !== null && Array.isArray(body.notifications),
  });
}

function opLike(uid) {
  const postId = 1 + Math.floor(Math.random() * Math.max(1, TOTAL_POSTS));
  const res = http.post(`${BASE_URL}/posts/${postId}/like`, null, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '点赞' },
  });
  recordResult(res, {
    '点赞返回 204': (r) => r.status === 204,
  });
}

function opPost(uid, seq) {
  const reqId = requestKey('s08l', safeRunTag, seq);
  const payload = JSON.stringify({
    body: pickChinesePost(seq, `对照#${seq}`),
    client_request_id: reqId,
  });
  const res = http.post(`${BASE_URL}/posts`, payload, {
    headers: jsonHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '发帖' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '发帖返回 201': (r) => r.status === 201,
    '发帖返回有效帖子 ID': () => body !== null && typeof body.id === 'number' && body.id > 0,
  });
}

function opFollow(uid) {
  let target = 1 + Math.floor(Math.random() * Math.max(2, TOTAL_USERS - 6));
  if (target === uid) target = uid === 2 ? 3 : 2;
  const res = http.post(`${BASE_URL}/users/user${target}/follow`, null, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '关注' },
  });
  recordResult(res, {
    '关注返回 204': (r) => r.status === 204,
  });
}

// 严格沿用历史 mix.js 比例（99% 读 + 1% 写）：600 / 250 / 100 / 40 / 5 / 3 / 2
export function legacyMix() {
  const uid = randomOnlineUser();
  const seq = exec.scenario.iterationInTest;
  const roll = Math.random() * 1000;

  if (roll < 600) return opFeed(uid);
  if (roll < 850) return opUnread(uid);
  if (roll < 950) return opProfile(uid);
  if (roll < 990) return opInbox(uid);
  if (roll < 995) return opLike(uid);
  if (roll < 998) return opPost(uid, seq);
  return opFollow(uid);
}

export const handleSummary = makeSummaryHandler({
  id: 'S08_LEGACY',
  name: '历史配比混合读写对照 (99%读/1%写)',
  title: '历史配比混合压测报告',
  goal: `保留旧 mix.js 比例作横向对照，动态适配 ${ONLINE_USER_COUNT} 在线用户并补齐内容校验`,
  cacheState: '历史配比混合（mixed）',
  ...meta,
});
