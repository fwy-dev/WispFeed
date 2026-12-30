// 离线报告回归。只构造 k6 指标，不发送 HTTP 请求。
import exec from 'k6/execution';
import { makeSummaryHandler } from './lib/summary.js';

const build = makeSummaryHandler({ id: 'S01', name: '离线校验', durationSec: 10 });
function report(metrics) {
  const output = build({ metrics });
  const key = Object.keys(output).find((name) => name.endsWith('.json'));
  return JSON.parse(output[key]);
}

export default function () {
  const warmup = {
    http_reqs: { values: { count: 50 } },
    http_req_duration: { values: { med: 3, 'p(95)': 6 } },
    checks: { values: { rate: 1 } },
  };
  const empty = report(warmup);
  if (empty.requests !== 0 || empty.success_rps !== 0 || empty.ms.med !== null || empty.total_http_requests !== 50) {
    exec.test.abort('预热请求混入稳态数据');
  }
  const limited = report({
    ...warmup,
    biz_requests: { values: { count: 5 } },
    biz_success: { values: { passes: 0, rate: 0 } },
    biz_rate_limited: { values: { count: 5 } },
    biz_latency: { values: { med: 1 } },
  });
  if (limited.ms.med !== null || !limited.distorted_by_rate_limit || limited.success_requests !== 0) {
    exec.test.abort('限流耗时混入成功延迟');
  }
  const mixed = report({
    ...warmup,
    biz_requests: { values: { count: 20 } },
    biz_success: { values: { passes: 18, rate: 0.9 } },
    biz_success_latency: { values: { med: 8, 'p(95)': 12 } },
    biz_server_errors: { values: { count: 2 } },
  });
  if (mixed.ms.med !== 8 || mixed.success_rps !== 1.8 || mixed.business_success_rate !== 90 || mixed.failed !== 2) {
    exec.test.abort('稳态吞吐、成功率或延迟统计错误');
  }
}
