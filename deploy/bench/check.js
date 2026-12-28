// 空库也能检查网关和公开接口。认证模式只从本轮压测专用文件读取令牌。
import http from 'k6/http';
import { check, sleep } from 'k6';
import { SharedArray } from 'k6/data';
import exec from 'k6/execution';

const mode = __ENV.MODE;
const auth = mode === 'load';
const tokens = auth ? new SharedArray('bench', () => JSON.parse(open('/load/tokens.json'))) : [];
export const options = {
  vus: 1,
  iterations: auth ? Number(__ENV.REQUESTS) : 1,
  thresholds: { checks: ['rate==1'], http_req_failed: ['rate==0'] },
  summaryTrendStats: ['med', 'p(95)', 'p(99)'],
};

export default function () {
  const headers = auth ? { Authorization: 'Bearer ' + tokens[exec.scenario.iterationInTest % tokens.length] } : {};
  const path = auth ? '/feed' : '/explore?limit=1';
  const r = http.get(__ENV.BASE_URL + path, { headers, timeout: '5s' });
  check(r, {
    '网关返回成功': res => res.status === 200,
    '帖子列表符合预期': res => {
      try {
        const posts = res.json('posts');
        return Array.isArray(posts) && (auth ? posts.length > 0 : posts.length <= 1);
      } catch { return false; }
    },
  });
  if (auth) sleep(0.2);
}

export function handleSummary(data) {
  const m = data.metrics;
  const report = {
    mode, time: new Date().toISOString(), requests: m.http_reqs?.values.count ?? 0,
    failed: m.http_req_failed?.values.passes, checks: m.checks?.values.rate,
    ms: m.http_req_duration?.values,
  };
  return { stdout: JSON.stringify(report) + '\n', [`/results/${mode}.json`]: JSON.stringify(report, null, 2) };
}
