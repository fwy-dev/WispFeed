// S08：全业务中文混合读写（纳入关注流、推荐与热榜、已读上报、通知、私信、评论、点赞、发帖、关注）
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
  pickChineseComment,
  pickChineseDM,
  pickChinesePost,
  randomOnlineUser,
  recordResult,
  requestKey,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('mixedWorkload');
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
    '关注流排序正确无重复': () => valid.ok,
  });
}

function opExploreOrHot(uid) {
  const isHot = Math.random() < 0.5;
  const path = isHot ? '/explore/hot' : '/explore';
  const res = http.get(`${BASE_URL}${path}`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: isHot ? '中文热榜' : '推荐广场' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '广场或热榜返回 200': (r) => r.status === 200,
    '广场或热榜包含 posts 数组': () => body !== null && Array.isArray(body.posts),
  });
}

function opUnread(uid) {
  const isDM = Math.random() < 0.35;
  const path = isDM ? '/messages/unread' : '/notifications/unread';
  const res = http.get(`${BASE_URL}${path}`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: isDM ? '私信未读数' : '通知未读数' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '未读计数返回 200': (r) => r.status === 200,
    '未读计数返回数值字段': () => body !== null && typeof body.unread === 'number',
  });
}

function opProfilePosts(uid) {
  const target = randomOnlineUser();
  const res = http.get(`${BASE_URL}/users/user${target}/posts`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '个人主页动态' },
  });
  const body = parseJSONSafe(res);
  const valid = validateFeedPage(body, true);
  recordResult(res, {
    '个人主页返回 200': (r) => r.status === 200,
    '个人主页帖子列表有效': () => valid.ok,
  });
}

function opInbox(uid) {
  const isDM = Math.random() < 0.4;
  const path = isDM ? '/messages' : '/notifications';
  const res = http.get(`${BASE_URL}${path}`, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: isDM ? '私信会话列表' : '通知收件箱' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '收件箱返回 200': (r) => r.status === 200,
    '收件箱返回列表数组': () =>
      body !== null && Array.isArray(isDM ? body.conversations : body.notifications),
  });
}

function opRecordSeen(uid) {
  const p1 = 1 + Math.floor(Math.random() * Math.max(1, TOTAL_POSTS));
  const p2 = 1 + Math.floor(Math.random() * Math.max(1, TOTAL_POSTS));
  const res = http.post(`${BASE_URL}/me/seen`, JSON.stringify({ post_ids: [p1, p2] }), {
    headers: jsonHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '已读帖子上报' },
  });
  recordResult(res, {
    '已读上报返回 204': (r) => r.status === 204,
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
  const reqId = requestKey('s08', safeRunTag, seq);
  const payload = JSON.stringify({
    body: pickChinesePost(seq, `混合#${seq}`),
    client_request_id: reqId,
  });
  const res = http.post(`${BASE_URL}/posts`, payload, {
    headers: jsonHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '发布动态' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '发布动态返回 201': (r) => r.status === 201,
    '发布动态返回有效 ID': () => body !== null && typeof body.id === 'number' && body.id > 0,
  });
}

function opComment(uid, seq) {
  const postId = 1 + Math.floor(Math.random() * Math.max(1, TOTAL_POSTS));
  const payload = JSON.stringify({
    body: pickChineseComment(seq),
  });
  const res = http.post(`${BASE_URL}/posts/${postId}/comments`, payload, {
    headers: jsonHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '发表评论' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '发表评论返回 201': (r) => r.status === 201,
    '发表评论返回有效 ID': () => body !== null && typeof body.id === 'number' && body.id > 0,
  });
}

function opSendDM(seq) {
  // 在确定互关对（user1/user2/user3）之间发送私信，验证真实私信写入与未互关隔离并存。
  const pairs = [
    [1, 2],
    [2, 1],
    [1, 3],
    [3, 1],
    [2, 3],
    [3, 2],
  ];
  const [sender, peer] = pairs[seq % pairs.length];
  const payload = JSON.stringify({
    body: pickChineseDM(seq),
    client_id: requestKey('s08dm', safeRunTag, seq),
  });
  const res = http.post(`${BASE_URL}/messages/${peer}`, payload, {
    headers: jsonHeaders(sender),
    timeout: TIMEOUT,
    tags: { name: '发送私信' },
  });
  const body = parseJSONSafe(res);
  recordResult(res, {
    '互关私信发送返回 201': (r) => r.status === 201,
    '私信返回有效 ID': () => body !== null && typeof body.id === 'number' && body.id > 0,
  });
}

function opFollow(uid) {
  let target = 1 + Math.floor(Math.random() * Math.max(2, TOTAL_USERS - 6));
  if (target === uid) target = uid === 2 ? 3 : 2;
  const res = http.post(`${BASE_URL}/users/user${target}/follow`, null, {
    headers: authHeaders(uid),
    timeout: TIMEOUT,
    tags: { name: '关注用户' },
  });
  recordResult(res, {
    '关注操作返回 204': (r) => r.status === 204,
  });
}

// 每 1000 次请求覆盖全业务：85% 读（关注流/推荐/热榜/未读/主页/通知/私信列表）+ 15% 写（已读上报/点赞/发帖/评论/私信/关注）
export function mixedWorkload() {
  const uid = randomOnlineUser();
  const seq = exec.scenario.iterationInTest;
  const roll = Math.random() * 1000;

  if (roll < 450) return opFeed(uid);
  if (roll < 550) return opExploreOrHot(uid);
  if (roll < 710) return opUnread(uid);
  if (roll < 790) return opProfilePosts(uid);
  if (roll < 850) return opInbox(uid);
  if (roll < 900) return opRecordSeen(uid);
  if (roll < 940) return opLike(uid);
  if (roll < 960) return opPost(uid, seq);
  if (roll < 980) return opComment(uid, seq);
  if (roll < 990) return opSendDM(seq);
  return opFollow(uid);
}

export const handleSummary = makeSummaryHandler({
  id: 'S08',
  name: '全业务中文混合读写',
  title: 'Feed 全业务综合容量压测报告',
  goal: `覆盖关注流、推荐热榜、已读上报、通知、私信、评论、点赞与发帖（自适应 ${ONLINE_USER_COUNT} 在线用户）`,
  cacheState: '全业务读写混合（mixed）',
  ...meta,
});
