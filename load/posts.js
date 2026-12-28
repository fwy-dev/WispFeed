// 以接口可响应的速度持续发帖
import http from 'k6/http';
import { bearer } from './auth.js';

export { handleSummary } from './summary.js';

export const options = {
  vus: Number(__ENV.VUS || 20),
  duration: '20s',
  iterations: Number(__ENV.POSTS) || undefined, // 设置 POSTS=500 后发满五百条即停止
  summaryTrendStats: ['med', 'p(99)'],
};

// 由粉丝最多的前 AUTHORS 个账号发帖
const authors = Number(__ENV.AUTHORS || 100000);
// FIRST 指定起始账号排名
const first = Number(__ENV.FIRST || 1);

export default function () {
  const id = first + Math.floor(Math.random() * authors);
  http.post(`${__ENV.BASE_URL}/posts`, JSON.stringify({ body: 'a post from the load test' }), {
    headers: { Authorization: bearer(id), 'Content-Type': 'application/json' },
  });
}
