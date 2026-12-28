// 按接口响应速度连续读取首页
import http from 'k6/http';
import { bearer } from './auth.js';

export { handleSummary } from './summary.js';

export const options = {
  vus: Number(__ENV.VUS || 20),
  duration: '20s',
  summaryTrendStats: ['med', 'p(99)'],
};

// 参与读取的不同账号数
const readers = Number(__ENV.READERS || 100000);

export default function () {
  const id = 1 + Math.floor(Math.random() * readers);
  http.get(`${__ENV.BASE_URL}/feed`, {
    headers: { Authorization: bearer(id) },
  });
}
