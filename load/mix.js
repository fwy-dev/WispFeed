// 模拟大量在线用户混合读写
import http from 'k6/http';
import { bearer } from './auth.js';
import exec from 'k6/execution';

const BASE = __ENV.BASE_URL;
// 同时在线的不同用户数
const ONLINE = 20000;
const TIME = __ENV.TIME || '30s';

// 开放模式按固定到达率发起请求
const open = {
  executor: 'constant-arrival-rate',
  rate: Number(__ENV.RATE || 500),
  timeUnit: '1s',
  duration: TIME,
  preAllocatedVUs: 2000,
};
// 封闭模式维持固定并发用户数
const closed = { executor: 'constant-vus', vus: Number(__ENV.VUS), duration: TIME };

const scenarios = { mix: __ENV.VUS ? closed : open };
// 设置 SPIKE=500 可在二十秒后突增到每秒五百次发帖
if (__ENV.SPIKE) {
  scenarios.spike = {
    executor: 'constant-arrival-rate',
    exec: 'post',
    startTime: '20s',
    rate: Number(__ENV.SPIKE),
    timeUnit: '1s',
    duration: '10s',
    preAllocatedVUs: 500,
  };
}
// 设置 STAR=400 可模拟热门账号发帖后粉丝集中访问
if (__ENV.STAR) {
  scenarios.star = { executor: 'per-vu-iterations', exec: 'star', startTime: '20s', vus: 1, iterations: 1 };
  scenarios.crowd = {
    executor: 'constant-arrival-rate',
    exec: 'fan',
    startTime: '22s',
    rate: Number(__ENV.STAR),
    timeUnit: '1s',
    duration: '15s',
    preAllocatedVUs: 500,
  };
}

export const options = { scenarios, summaryTrendStats: ['med', 'p(99)'] };

// 普通用户从 2 到 20001，保留 1 号热门账号
const someone = () => 2 + Math.floor(Math.random() * ONLINE);
const as = (id) => ({ Authorization: bearer(id) });
const json = (id) => ({ ...as(id), 'Content-Type': 'application/json' });

// 每千次请求包含 990 次读和 10 次写
const mix = [
  [600, feed],
  [250, unread],
  [100, profile],
  [40, inbox],
  [5, like],
  [3, post],
  [2, follow],
];

export default function () {
  let n = Math.random() * 1000;
  for (const [share, request] of mix) {
    if ((n -= share) < 0) return request();
  }
}

function feed() {
  http.get(`${BASE}/feed`, { headers: as(someone()) });
}

function unread() {
  http.get(`${BASE}/notifications/unread`, { headers: as(someone()) });
}

// 使用统一标签合并不同 ID 的请求
function profile() {
  http.get(`${BASE}/users/user${someone()}/posts`, { tags: { name: 'profile' } });
}

function inbox() {
  http.get(`${BASE}/notifications`, { headers: as(someone()) });
}

function like() {
  const id = 1 + Math.floor(Math.random() * 2000000);
  http.post(`${BASE}/posts/${id}/like`, null, { headers: as(someone()), tags: { name: 'like' } });
}

export function post() {
  const body = JSON.stringify({ body: 'a post from the mix' });
  http.post(`${BASE}/posts`, body, { headers: json(someone()) });
}

function follow() {
  const other = `user${1 + Math.floor(Math.random() * 100000)}`;
  http.post(`${BASE}/users/${other}/follow`, null, { headers: as(someone()), tags: { name: 'follow' } });
}

// 最热门账号发布一次帖子
export function star() {
  http.post(`${BASE}/posts`, JSON.stringify({ body: 'big news' }), { headers: json(1) });
}

// 粉丝打开热门账号主页并点赞最新帖子
export function fan() {
  const page = http.get(`${BASE}/users/user1/posts`, { tags: { name: 'profile' } });
  const newest = page.json('posts.0.id');
  const headers = as(2 + exec.scenario.iterationInTest);
  http.post(`${BASE}/posts/${newest}/like`, null, { headers, tags: { name: 'like' } });
}

// 将混合测试指标合并到一行，便于比较
export function handleSummary(data) {
  const m = data.metrics;
  const ms = (stat) => `${m.http_req_duration.values[stat].toFixed(1)} ms`.padStart(9);
  const n = (v, width) => String(v).padStart(width);
  const dropped = m.dropped_iterations ? m.dropped_iterations.values.count : 0;
  const line = [
    `asked ${n(__ENV.VUS ? '-' : __ENV.RATE || 500, 4)}`,
    `done ${n(m.http_reqs.values.rate.toFixed(0), 4)}`,
    `p50 ${ms('med')}`,
    `p99 ${ms('p(99)')}`,
    `failed ${n(m.http_req_failed.values.passes, 5)}`,
    `dropped ${n(dropped, 5)}`,
  ];
  return { stdout: `${line.join('   ')}\n` };
}
