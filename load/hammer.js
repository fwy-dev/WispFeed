// 使用单个账号持续高频发帖
import http from 'k6/http';
import { bearer } from './auth.js';
import { Counter } from 'k6/metrics';

import { handleSummary as fourNumbers } from './summary.js';

export const options = {
  vus: Number(__ENV.VUS || 100), // 单个客户端使用的并发连接数
  duration: '20s',
  summaryTrendStats: ['med', 'p(99)'],
};

const made = new Counter('posts_made'); // 发帖成功次数
const refused = new Counter('refused'); // 达到限流上限次数

const post = JSON.stringify({ body: 'FREE FOLLOWERS, CLICK HERE' });
const headers = { Authorization: bearer(16726), 'Content-Type': 'application/json' };

export default function () {
  const res = http.post(`${__ENV.BASE_URL}/posts`, post, { headers });
  made.add(res.status === 201 ? 1 : 0);
  refused.add(res.status === 429 ? 1 : 0);
}

// 除常规指标外还输出该账号的发帖结果
export function handleSummary(data) {
  const out = fourNumbers(data);
  const count = (name) => data.metrics[name].values.count;
  out.stdout += `posts made           ${count('posts_made')}\n`;
  out.stdout += `refused with a 429   ${count('refused')}\n\n`;
  return out;
}
