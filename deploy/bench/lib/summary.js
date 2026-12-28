// 统一中文压测报告生成器：同时输出终端中文摘要、中文 Markdown 报告与结构化 JSON 原始数据。
import {
  BIG_THRESHOLD,
  LIMIT_DESC,
  LIMIT_MODE,
  RESULTS_SUBDIR,
  RUN_ID,
  SEED_SCALE,
  TOTAL_POSTS,
  TOTAL_USERS,
} from './common.js';

function visualWidth(str) {
  let w = 0;
  for (const ch of String(str)) {
    w += ch.charCodeAt(0) > 0x7f ? 2 : 1;
  }
  return w;
}

function padRight(str, width) {
  const gap = Math.max(1, width - visualWidth(str));
  return String(str) + ' '.repeat(gap);
}

function centerText(str, width) {
  const w = visualWidth(str);
  if (w >= width) return str;
  const left = Math.floor((width - w) / 2);
  return ' '.repeat(left) + str;
}

function fmtNum(v, digits = 1) {
  if (v === null || v === undefined || Number.isNaN(Number(v))) return '--';
  return Number(v).toFixed(digits);
}

function fmtInt(v) {
  if (v === null || v === undefined || Number.isNaN(Number(v))) return '0';
  return String(Math.round(Number(v)));
}

function extractLatency(metric) {
  if (!metric || !metric.values) {
    return { avg: null, p50: null, p95: null, p99: null, max: null };
  }
  const v = metric.values;
  return {
    avg: v.avg ?? null,
    p50: v.med ?? v['p(50)'] ?? null,
    p95: v['p(95)'] ?? null,
    p99: v['p(99)'] ?? null,
    max: v.max ?? null,
  };
}

function collectChecks(rootGroup) {
  const out = [];
  const walk = (g) => {
    if (!g) return;
    if (Array.isArray(g.checks)) {
      for (const c of g.checks) {
        const total = (c.passes || 0) + (c.fails || 0);
        out.push({
          name: c.name,
          passes: c.passes || 0,
          fails: c.fails || 0,
          rate: total > 0 ? (c.passes / total) * 100 : 100,
        });
      }
    }
    if (Array.isArray(g.groups)) {
      for (const sub of g.groups) walk(sub);
    }
  };
  walk(rootGroup);
  return out;
}

/**
 * 构建 k6 handleSummary(data) 回调。
 * @param {object} meta
 * @param {string} meta.id           场景编号，如 S01
 * @param {string} meta.name         中文场景名称
 * @param {string} [meta.title]      报告大标题
 * @param {string} [meta.goal]       核心验证目标
 * @param {string} [meta.cacheState] 缓存状态：cold / hot / mixed
 * @param {number} [meta.rate]       目标速率（次迭代/秒）
 * @param {number} [meta.warmupSec]  预热时长（秒）
 * @param {number} [meta.durationSec] 稳态时长（秒）
 * @param {Array<{label:string, metric:string}>} [meta.extraTrends] 额外分组延迟指标（如 S04 的 0/1/4/16/64/65）
 */
export function makeSummaryHandler(meta) {
  return function handleSummary(data) {
    const m = data.metrics || {};
    const nowISO = new Date().toISOString();

    const steadyRequests = m.biz_requests?.values?.count ?? m.http_reqs?.values?.count ?? 0;
    const totalHttpReqs = m.http_reqs?.values?.count ?? steadyRequests;
    const rateLimited = m.biz_rate_limited?.values?.count ?? 0;
    const serverErrors = m.biz_server_errors?.values?.count ?? 0;
    const validationFailed = m.biz_validation_failed?.values?.count ?? 0;
    const timeouts = m.biz_timeouts?.values?.count ?? 0;
    const droppedIterations = m.dropped_iterations?.values?.count ?? 0;

    const bizSuccessRate =
      m.biz_success?.values?.rate !== undefined
        ? m.biz_success.values.rate * 100
        : m.checks?.values?.rate !== undefined
          ? m.checks.values.rate * 100
          : 0;
    const successCount =
      m.biz_success?.values?.passes !== undefined
        ? m.biz_success.values.passes
        : Math.max(0, steadyRequests - rateLimited - serverErrors - validationFailed - timeouts);

    const runDurationSec =
      meta.durationSec && meta.durationSec > 0
        ? meta.durationSec
        : Math.max(0.001, (data.state?.testRunDurationMs || 1000) / 1000);
    const successRPS = successCount / Math.max(0.001, runDurationSec);
    const totalRPS = steadyRequests / Math.max(0.001, runDurationSec);

    // 严格使用仅业务成功请求耗时（biz_success_latency）；若成功数为 0（如 100% 限流/失败），显示 -- 绝不拿 429 耗时冒充。
    const hasSuccessLatency =
      successCount > 0 &&
      m.biz_success_latency &&
      m.biz_success_latency.values &&
      m.biz_success_latency.values.med !== undefined;
    const latency =
      steadyRequests > 0 && successCount === 0
        ? { avg: null, p50: null, p95: null, p99: null, max: null }
        : extractLatency(hasSuccessLatency ? m.biz_success_latency : m.biz_latency || m.http_req_duration);
    const allLatency = extractLatency(m.biz_latency || m.http_req_duration);
    const rateLimitLatency = m.biz_ratelimit_latency ? extractLatency(m.biz_ratelimit_latency) : null;
    const rateLimitedRatio = steadyRequests > 0 ? (rateLimited / steadyRequests) * 100 : 0;
    const distortedByRateLimit = rateLimitedRatio >= 5.0;
    const visibility = m.post_visibility_ms ? extractLatency(m.post_visibility_ms) : null;
    const checksList = collectChecks(data.root_group);

    const extraGroups = [];
    if (Array.isArray(meta.extraTrends)) {
      for (const item of meta.extraTrends) {
        if (m[item.metric]) {
          extraGroups.push({
            label: item.label,
            metric: item.metric,
            ...extractLatency(m[item.metric]),
          });
        }
      }
    }

    const title = meta.title || 'Feed 关注流压测报告';
    const datasetDesc = `${TOTAL_USERS} 用户 / ${TOTAL_POSTS} 帖子 (${SEED_SCALE})`;
    const durationDesc =
      meta.warmupSec && meta.warmupSec > 0
        ? `${runDurationSec} 秒（另有预热 ${meta.warmupSec} 秒）`
        : `${runDurationSec} 秒`;

    // 1. 生成中文终端测试摘要（严格按视觉宽度对齐）
    const line = '════════════════════════════════════════════';
    const rows = [
      ['测试场景', `${meta.id} ${meta.name}`],
      ['限流模式', LIMIT_DESC],
      ['测试数据', datasetDesc],
      ['测试时长', durationDesc],
    ];
    if (meta.rate) rows.push(['目标速率', `${meta.rate} 次迭代/秒`]);
    if (meta.cacheState) rows.push(['缓存状态', meta.cacheState]);

    const perfRows = [
      ['请求总数', fmtInt(steadyRequests)],
      ['成功吞吐量', `${fmtNum(successRPS, 1)} req/s`],
      ['业务成功率', `${fmtNum(bizSuccessRate, 2)} %`],
      ['P50 响应时间', `${fmtNum(latency.p50, 1)} ms`],
      ['P95 响应时间', `${fmtNum(latency.p95, 1)} ms`],
      ['P99 响应时间', `${fmtNum(latency.p99, 1)} ms`],
    ];
    if (visibility && visibility.p50 !== null) {
      perfRows.push(['可见延迟 P50', `${fmtNum(visibility.p50, 1)} ms`]);
      perfRows.push(['可见延迟 P95', `${fmtNum(visibility.p95, 1)} ms`]);
    }

    const errRows = [
      ['限流请求', rateLimited > 0 ? `${fmtInt(rateLimited)} (${fmtNum(rateLimitedRatio, 1)}%)` : '0'],
      ['服务端错误', fmtInt(serverErrors)],
      ['业务校验失败', fmtInt(validationFailed)],
      ['超时请求', fmtInt(timeouts)],
      ['未执行迭代', fmtInt(droppedIterations)],
    ];

    const outLines = [
      '',
      line,
      centerText(title, 44),
      line,
      '',
      ...rows.map(([k, v]) => `${padRight(k, 16)}${v}`),
      '',
      ...perfRows.map(([k, v]) => `${padRight(k, 16)}${v}`),
      '',
      ...errRows.map(([k, v]) => `${padRight(k, 16)}${v}`),
    ];

    if (distortedByRateLimit) {
      outLines.push('');
      outLines.push(
        `[防失真提示] 本轮有 ${fmtNum(rateLimitedRatio, 1)}% 请求触发 429 限流，当前结果仅代表「限流保护能力」，`
      );
      outLines.push(
        '不能代表纯业务处理容量；上方 P50/P95/P99 已剔除 429 耗时，测纯容量请切换 capacity 模式独立记录。'
      );
    }

    if (extraGroups.length > 0) {
      outLines.push('');
      outLines.push('分组延迟对照（P50 / P95 / P99，单位 ms）：');
      for (const g of extraGroups) {
        outLines.push(
          `  ${padRight(g.label, 14)}${fmtNum(g.p50, 1)} / ${fmtNum(g.p95, 1)} / ${fmtNum(g.p99, 1)} ms`
        );
      }
    }
    outLines.push('', line, '');
    const stdoutText = outLines.join('\n');

    // 2. 生成结构化 JSON 原始数据（明确区分 limit_mode，避免保护能力与容量能力混为一谈）
    const reportJSON = {
      run_id: RUN_ID,
      scenario_id: meta.id,
      scenario_name: meta.name,
      mode: meta.id,
      limit_mode: LIMIT_MODE,
      limit_desc: LIMIT_DESC,
      distorted_by_rate_limit: distortedByRateLimit,
      time: nowISO,
      goal: meta.goal || '',
      cache_state: meta.cacheState || 'mixed',
      dataset: {
        scale: SEED_SCALE,
        users: TOTAL_USERS,
        posts: TOTAL_POSTS,
        big_threshold: BIG_THRESHOLD,
      },
      config: {
        rate: meta.rate || null,
        warmup_seconds: meta.warmupSec || 0,
        duration_seconds: runDurationSec,
      },
      requests: steadyRequests,
      total_http_requests: totalHttpReqs,
      success_requests: successCount,
      success_rps: Number(successRPS.toFixed(2)),
      total_rps: Number(totalRPS.toFixed(2)),
      business_success_rate: Number(bizSuccessRate.toFixed(2)),
      checks: Number((bizSuccessRate / 100).toFixed(4)),
      failed: rateLimited + serverErrors + validationFailed + timeouts,
      ms: {
        avg: latency.avg,
        med: latency.p50,
        'p(95)': latency.p95,
        'p(99)': latency.p99,
        max: latency.max,
      },
      all_requests_ms: {
        avg: allLatency.avg,
        med: allLatency.p50,
        'p(95)': allLatency.p95,
        'p(99)': allLatency.p99,
        max: allLatency.max,
      },
      rate_limited_ms: rateLimitLatency,
      visibility_ms: visibility,
      errors: {
        rate_limited: rateLimited,
        rate_limited_ratio_pct: Number(rateLimitedRatio.toFixed(2)),
        server_errors: serverErrors,
        validation_failed: validationFailed,
        timeouts,
        dropped_iterations: droppedIterations,
      },
      extra_groups: extraGroups,
      check_details: checksList,
    };

    // 3. 生成中文 Markdown 性能报告
    const mdLines = [
      `# ${title}（${meta.id} ${meta.name}）`,
      '',
      `- **运行编号**：\`${RUN_ID}\``,
      `- **限流模式**：${LIMIT_DESC}（\`${LIMIT_MODE}\`）`,
      `- **测试时间（UTC）**：${nowISO}`,
      `- **核心验证目标**：${meta.goal || meta.name}`,
      `- **测试数据**：${datasetDesc}，大 V 阈值 \`BIG_ACCOUNT=${BIG_THRESHOLD}\``,
      `- **测试时长**：${durationDesc}${meta.rate ? `，目标速率 **${meta.rate} 次迭代/秒**` : ''}`,
      `- **缓存状态**：${meta.cacheState || 'mixed'}`,
      '',
    ];
    if (distortedByRateLimit) {
      mdLines.push(
        `> **防失真说明**：本轮共有 **${fmtInt(rateLimited)}** 次（**${fmtNum(rateLimitedRatio, 1)}%**）请求触发 429 限流，本报告仅反映限流保护能力，不可直接等同于纯业务处理容量。下方延迟分位已剔除 429 响应耗时。`,
        ''
      );
    }
    mdLines.push(
      '## 核心性能指标（仅计成功业务请求延迟）',
      '',
      '| 指标 | 数值 |',
      '| --- | ---: |',
      `| 请求总数（稳态） | ${fmtInt(steadyRequests)} |`,
      `| 成功吞吐量 | ${fmtNum(successRPS, 1)} req/s |`,
      `| 业务成功率 | ${fmtNum(bizSuccessRate, 2)} % |`,
      `| P50 响应时间（成功） | ${fmtNum(latency.p50, 1)} ms |`,
      `| P95 响应时间（成功） | ${fmtNum(latency.p95, 1)} ms |`,
      `| P99 响应时间（成功） | ${fmtNum(latency.p99, 1)} ms |`,
      `| 最大响应时间（成功） | ${fmtNum(latency.max, 1)} ms |`
    );

    if (visibility && visibility.p50 !== null) {
      mdLines.push(`| 发帖可见延迟 P50 | ${fmtNum(visibility.p50, 1)} ms |`);
      mdLines.push(`| 发帖可见延迟 P95 | ${fmtNum(visibility.p95, 1)} ms |`);
      mdLines.push(`| 发帖可见延迟 P99 | ${fmtNum(visibility.p99, 1)} ms |`);
    }

    mdLines.push(
      '',
      '## 错误与限流分解',
      '',
      '| 类型 | 次数 |',
      '| --- | ---: |',
      `| 限流请求（429） | ${fmtInt(rateLimited)} |`,
      `| 服务端错误（5xx） | ${fmtInt(serverErrors)} |`,
      `| 业务校验失败 | ${fmtInt(validationFailed)} |`,
      `| 超时请求 | ${fmtInt(timeouts)} |`,
      `| 未执行迭代（dropped） | ${fmtInt(droppedIterations)} |`
    );

    if (extraGroups.length > 0) {
      mdLines.push(
        '',
        '## 分组延迟对照',
        '',
        '| 分组 | P50 (ms) | P95 (ms) | P99 (ms) | Max (ms) |',
        '| --- | ---: | ---: | ---: | ---: |'
      );
      for (const g of extraGroups) {
        mdLines.push(
          `| ${g.label} | ${fmtNum(g.p50, 1)} | ${fmtNum(g.p95, 1)} | ${fmtNum(g.p99, 1)} | ${fmtNum(g.max, 1)} |`
        );
      }
    }

    if (checksList.length > 0) {
      mdLines.push(
        '',
        '## 中文业务断言明细',
        '',
        '| 断言项 | 通过 | 失败 | 通过率 |',
        '| --- | ---: | ---: | ---: |'
      );
      for (const c of checksList) {
        mdLines.push(`| ${c.name} | ${c.passes} | ${c.fails} | ${fmtNum(c.rate, 2)} % |`);
      }
    }
    mdLines.push('');

    const prefix = RESULTS_SUBDIR ? `/results/${RESULTS_SUBDIR}` : '/results';
    return {
      stdout: stdoutText,
      [`${prefix}/${RUN_ID}.json`]: JSON.stringify(reportJSON, null, 2) + '\n',
      [`${prefix}/${RUN_ID}.md`]: mdLines.join('\n'),
    };
  };
}
