// 大量用户同时为同一帖子点赞
import http from 'k6/http';
import { bearer } from './auth.js';
import exec from 'k6/execution';

export { handleSummary } from './summary.js';

export const options = {
  vus: Number(__ENV.VUS || 20),
  duration: '20s',
  summaryTrendStats: ['med', 'p(99)'],
};

// 用 POST 变量指定目标帖子
const post = Number(__ENV.POST || 0);

export default function () {
  // 每次使用不同用户，避免重复点赞
  const user = 1 + (exec.scenario.iterationInTest % 100000);
  const id = post || 1 + Math.floor(Math.random() * 2000000);
  http.post(`${__ENV.BASE_URL}/posts/${id}/like`, null, {
    headers: { Authorization: bearer(user) },
    tags: { name: 'like' }, // 统一请求标签，避免按帖子拆分指标
  });
}
