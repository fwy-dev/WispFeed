// 以固定到达率模拟集中发帖
import http from 'k6/http';
import { bearer } from './auth.js';

export { handleSummary } from './summary.js';

export const options = {
  scenarios: {
    storm: {
      executor: 'constant-arrival-rate',
      rate: Number(__ENV.RATE || 400), // 每秒新增帖子数
      timeUnit: '1s',
      duration: '20s',
      preAllocatedVUs: 100,
      maxVUs: 400,
    },
  },
  summaryTrendStats: ['med', 'p(99)'],
};

export default function () {
  const id = 1 + Math.floor(Math.random() * 100000);
  http.post(`${__ENV.BASE_URL}/posts`, JSON.stringify({ body: 'a post from the storm' }), {
    headers: { Authorization: bearer(id), 'Content-Type': 'application/json' },
  });
}
