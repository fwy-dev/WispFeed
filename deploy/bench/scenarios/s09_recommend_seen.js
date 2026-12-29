// S09：推荐首页及已读上报（验证 /explore、/explore/hot、/me/seen 读与 POST /me/seen 去重上报开销及可见性）
import http from 'k6/http';
import {
  BASE_URL,
  TIMEOUT,
  authHeaders,
  buildRateScenarios,
  jsonHeaders,
  parseJSONSafe,
  randomOnlineUser,
  recordResult,
  validateFeedPage,
} from '../lib/common.js';
import { makeSummaryHandler } from '../lib/summary.js';

const { scenarios, meta } = buildRateScenarios('recommendAndSeen');

export const options = {
  scenarios,
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export function recommendAndSeen() {
  const uid = randomOnlineUser();
  const headers = authHeaders(uid);

  // 1) 读取推荐候选（广场最新或热榜）
  const useHot = Math.random() < 0.4;
  const path = useHot ? '/explore/hot?limit=20&window_only=1' : '/explore?limit=40';
  const listRes = http.get(`${BASE_URL}${path}`, {
    headers,
    timeout: TIMEOUT,
    tags: { name: useHot ? '推荐热榜' : '推荐广场' },
  });
  const listBody = parseJSONSafe(listRes);
  const validList = useHot
    ? { ok: listBody?.source === 'window' && Array.isArray(listBody.posts) }
    : validateFeedPage(listBody, false);
  recordResult(listRes, {
    '推荐候选接口返回 200': (r) => r.status === 200,
    '推荐候选返回合法帖子列表': () => validList.ok,
  });

  // 2) 拉取当前用户的 7 天已读去重记录
  const seenGet = http.get(`${BASE_URL}/me/seen`, {
    headers,
    timeout: TIMEOUT,
    tags: { name: '拉取已读记录' },
  });
  const seenBody = parseJSONSafe(seenGet);
  recordResult(seenGet, {
    '已读记录查询返回 200': (r) => r.status === 200,
    '已读记录包含 post_ids 数组': () => seenBody !== null && Array.isArray(seenBody.post_ids),
  });

  // 3) 批量上报刚浏览的前 3 条帖子 ID
  if (listRes.status === 200 && listBody && Array.isArray(listBody.posts) && listBody.posts.length > 0) {
    const ids = listBody.posts.slice(0, 3).map((p) => p.id);
    const postRes = http.post(`${BASE_URL}/me/seen`, JSON.stringify({ post_ids: ids }), {
      headers: jsonHeaders(uid),
      timeout: TIMEOUT,
      tags: { name: '上报已读帖子' },
    });
    recordResult(postRes, {
      '已读上报返回 204': (r) => r.status === 204,
    });

    // 约 20% 概率回查 /me/seen，验证刚上报的帖子 ID 已持久写入 Redis ZSET。
    if (postRes.status === 204 && Math.random() < 0.2) {
      const verifyRes = http.get(`${BASE_URL}/me/seen`, {
        headers,
        timeout: TIMEOUT,
        tags: { name: '回查已读去重结果' },
      });
      const verifyBody = parseJSONSafe(verifyRes);
      const idSet = new Set((verifyBody && verifyBody.post_ids) || []);
      recordResult(verifyRes, {
        '已读回查返回 200': (r) => r.status === 200,
        '刚上报帖子 ID 已出现在已读记录中': () => ids.every((id) => idSet.has(id)),
      });
    }
  }
}

export const handleSummary = makeSummaryHandler({
  id: 'S09',
  name: '推荐首页及已读上报',
  title: '推荐与已读去重压测报告',
  goal: '验证广场/热榜推荐读取、/me/seen 拉取与批量上报的吞吐及写入可见性',
  cacheState: '推荐热榜与 Redis 已读集合',
  ...meta,
});
