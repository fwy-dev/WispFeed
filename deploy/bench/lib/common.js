// k6 中文压测公共库：令牌管理、数据集摘要加载、中文语料池、业务断言与稳态指标统计。
import { check, sleep } from 'k6';
import http from 'k6/http';
import { SharedArray } from 'k6/data';
import exec from 'k6/execution';
import { Counter, Rate, Trend } from 'k6/metrics';

export const BASE_URL = __ENV.BASE_URL || 'http://nginx:8080';
export const RUN_ID = __ENV.RUN_ID || `run-${Date.now()}`;
export const TIMEOUT = __ENV.HTTP_TIMEOUT || '5s';
export const LIMIT_MODE = (__ENV.BENCH_LIMIT_MODE || 'protected').toLowerCase() === 'capacity' ? 'capacity' : 'protected';
export const LIMIT_DESC =
  __ENV.BENCH_LIMIT_DESC ||
  (LIMIT_MODE === 'capacity'
    ? '容量模式（capacity · 隔离放宽限流）'
    : '保护模式（protected · 默认 IP 3000/min, User 60/min）');
export const RESULTS_SUBDIR = __ENV.BENCH_RESULTS_SUBDIR || LIMIT_MODE;

// 自定义业务统计指标（仅在正式 steady 阶段计入，排除预热阶段污染）
export const bizRequests = new Counter('biz_requests');
export const bizSuccess = new Rate('biz_success');
export const bizRateLimited = new Counter('biz_rate_limited');
export const bizServerErrors = new Counter('biz_server_errors');
export const bizValidationFailed = new Counter('biz_validation_failed');
export const bizTimeouts = new Counter('biz_timeouts');
// 分离「仅业务成功」与「全量/限流」耗时，避免大量 429 快速返回把整体延迟拉低导致结果失真。
export const bizLatency = new Trend('biz_latency', true);
export const bizSuccessLatency = new Trend('biz_success_latency', true);
export const bizRateLimitLatency = new Trend('biz_ratelimit_latency', true);
export const postVisibilityMs = new Trend('post_visibility_ms', true);

// 从隔离目录只读加载本轮压测专用短效 JWT
export const tokens = new SharedArray('bench_tokens', () => {
  return JSON.parse(open('/load/tokens.json'));
});

// 可选加载最新造数摘要（获取真实用户数、帖子数、大 V 阈值与 6 个路径测试账号）
const seedMetaArr = new SharedArray('seed_meta', () => {
  try {
    return [JSON.parse(open('/seed-out/latest.json'))];
  } catch {
    return [null];
  }
});

export const SEED_META = seedMetaArr[0];
export const TOTAL_USERS = tokens.length;
export const TOTAL_POSTS =
  (SEED_META && (SEED_META.total_posts || SEED_META.base_posts)) ||
  Number(__ENV.TOTAL_POSTS || TOTAL_USERS * 20);
export const BIG_THRESHOLD = (SEED_META && SEED_META.big_threshold) || Number(__ENV.BIG_THRESHOLD || 1000);
export const SEED_SCALE = (SEED_META && SEED_META.scale) || __ENV.SEED_SCALE || 'custom';

// 普通用户安全区间（跳过 user1 头号大 V 与末尾 6 个路径探针账号）
export const REGULAR_USER_START = 2;
export const REGULAR_USER_END = Math.max(REGULAR_USER_START, TOTAL_USERS - 6);
export const REGULAR_USER_COUNT = REGULAR_USER_END - REGULAR_USER_START + 1;
// 按实际数据集规模自适应在线活跃用户窗口（1k->200, 10k->2000, 100k->20000），避免写死 20000。
export const ONLINE_USER_COUNT = Math.min(
  Number(__ENV.BENCH_ONLINE_USERS || Math.max(200, Math.floor(REGULAR_USER_COUNT * 0.2))),
  REGULAR_USER_COUNT
);

// 末尾 6 个大 V 关注路径测试账号（0 / 1 / 4 / 16 / 64 / 65 位大 V）
export function getProbeUsers() {
  if (SEED_META && Array.isArray(SEED_META.probe_users) && SEED_META.probe_users.length === 6) {
    return SEED_META.probe_users.map((p) => ({
      userId: p.user_id,
      handle: p.handle,
      targetCelebrities: p.target_celebrities,
    }));
  }
  const targets = [0, 1, 4, 16, 64, 65];
  const start = Math.max(1, TOTAL_USERS - targets.length + 1);
  return targets.map((t, i) => ({
    userId: start + i,
    handle: `user${start + i}`,
    targetCelebrities: t,
  }));
}

export function bearer(userId) {
  const idx = userId - 1;
  const tok = tokens[idx];
  if (!tok) {
    throw new Error(`压测账号 user${userId} 缺少令牌（当前共 ${tokens.length} 个账号）`);
  }
  return `Bearer ${tok}`;
}

export function authHeaders(userId) {
  return { Authorization: bearer(userId) };
}

export function jsonHeaders(userId) {
  return {
    Authorization: bearer(userId),
    'Content-Type': 'application/json',
  };
}

// 确定性或随机选取普通用户 ID（范围 2 .. N-6）
export function randomRegularUser() {
  return REGULAR_USER_START + Math.floor(Math.random() * REGULAR_USER_COUNT);
}

// 在自适应在线活跃用户窗口内随机选取用户 ID
export function randomOnlineUser() {
  return REGULAR_USER_START + Math.floor(Math.random() * ONLINE_USER_COUNT);
}

export function roleIDs(role) {
  return new SharedArray(role, () => {
    const ids = JSON.parse(open('/load/roles.json'))[role];
    if (!ids?.length) throw new Error('缺少场景所需的账号分组 ' + role);
    return ids;
  });
}

// 预热与正式请求使用同一限流配置。遇到 429 等待配额恢复，其他失败直接终止。
export function warmFeed(uid) {
  for (let attempt = 0; attempt < 3; attempt++) {
    const res = http.get(BASE_URL + '/feed', {
      headers: authHeaders(uid),
      timeout: TIMEOUT,
      tags: { phase: 'setup', name: '关注流预热' },
    });
    if (res.status === 200 && validateFeedPage(parseJSONSafe(res)).ok) return;
    if (res.status !== 429) break;
    sleep(Math.max(1, Number(res.headers['Retry-After']) || 1));
  }
  throw new Error('关注流预热失败，用户 ' + uid);
}

export function isWarmup() {
  try {
    return exec.scenario && exec.scenario.name === 'warmup';
  } catch {
    return false;
  }
}

// k6 会为每个场景从 0 重新分配迭代编号，幂等键需区分预热与稳态。
export function requestKey(prefix, tag, seq) {
  return [prefix, tag, exec.scenario.name, seq].join('_');
}

// 解析时长字符串为秒数，便于生成报告与吞吐计算
export function parseDurationSeconds(raw) {
  if (typeof raw === 'number') return raw;
  const s = String(raw || '').trim();
  const m = s.match(/^(\d+(?:\.\d+)?)(ms|s|m|h)?$/);
  if (!m) return 0;
  const v = Number(m[1]);
  switch (m[2] || 's') {
    case 'ms':
      return v / 1000;
    case 'm':
      return v * 60;
    case 'h':
      return v * 3600;
    default:
      return v;
  }
}

// 构建标准的预热 + 稳态开放到达率（constant-arrival-rate）场景配置，控制 VU 占用以适应 WSL 内存。
export function buildRateScenarios(execName = 'default') {
  const rate = Number(__ENV.BENCH_RATE || 10);
  const warmup = __ENV.BENCH_WARMUP || '0s';
  const duration = __ENV.BENCH_DURATION || '15s';
  const warmupSec = parseDurationSeconds(warmup);
  const preAllocatedVUs = Number(__ENV.BENCH_PRE_VUS || Math.max(10, Math.min(200, rate * 2)));
  const maxVUs = Number(__ENV.BENCH_MAX_VUS || Math.max(40, Math.min(400, Math.max(preAllocatedVUs * 2, rate * 4))));

  const scenarios = {};
  if (warmupSec > 0) {
    scenarios.warmup = {
      executor: 'constant-arrival-rate',
      exec: execName,
      startTime: '0s',
      rate,
      timeUnit: '1s',
      duration: warmup,
      preAllocatedVUs,
      maxVUs,
      tags: { phase: 'warmup' },
    };
  }
  scenarios.steady = {
    executor: 'constant-arrival-rate',
    exec: execName,
    startTime: warmupSec > 0 ? warmup : '0s',
    rate,
    timeUnit: '1s',
    duration,
    preAllocatedVUs,
    maxVUs,
    tags: { phase: 'steady' },
  };
  return {
    scenarios,
    meta: {
      rate,
      warmupSec,
      durationSec: parseDurationSeconds(duration),
    },
  };
}

// ---------------------------------------------------------------------------
// 中文压测语料池（发帖、评论、私信）
// ---------------------------------------------------------------------------

const chinesePosts = [
  '今天在图书馆待了一下午，终于把高并发课程设计的核心模块写完了。',
  '最近在学习 Go 的并发控制与连接池调优，整理了一些压测实践经验。',
  '食堂二楼新开的番茄牛腩面窗口有人去试过吗？中午排队好长。',
  '傍晚操场的晚霞太好看了，天空从浅紫渐变到橘粉色，随手拍了几张。',
  '用 EXPLAIN ANALYZE 排查完一条 Feed 慢查询，调整索引顺序后延迟明显下降。',
  '给多级缓存加上 singleflight 和随机 TTL 之后，冷启动抖动稳了很多。',
  '早八居然没有迟到，奖励自己一杯少冰美式，继续推进今天的压测对比。',
  '刚把中文 UTF-8 数据集导入压测环境，单帖字节占用确实比英文大不少，值得记录。',
  '雨后校园石板路倒映着暖黄色路灯，晚自习回宿舍路上特别治愈。',
  '周末打算和室友去图书馆四楼互相监督复习，顺便把分布式笔记补完。',
];

const chineseComments = [
  '这个思路不错，我也准备在压测环境里试试。',
  '写得很清晰，特别是缓存回源和限流边界这部分很有启发。',
  '食堂二楼那个窗口我刚去吃过，分量挺足的！',
  '这张操场晚霞配色太舒服了，求问参数。',
  '同款图书馆靠窗位，下午光线好但确实容易犯困哈哈。',
  '先测清基线再做优化，前后对比才有说服力。',
];

const chineseDirectMessages = [
  '你好，请问你分享的 Go 并发学习资料在哪里可以找到？',
  '同学你好，今天下午两点去图书馆四楼自习吗？',
  '刚看到你的压测对比笔记，方便请教下连接池参数是怎么配的吗？',
  '傍晚操场的晚霞照片真好看，可以存下来当壁纸吗？',
];

export function pickChinesePost(seq, tag = '') {
  const base = chinesePosts[seq % chinesePosts.length];
  return tag ? `${base} [${tag}]` : base;
}

export function pickChineseComment(seq) {
  return chineseComments[seq % chineseComments.length];
}

export function pickChineseDM(seq) {
  return chineseDirectMessages[seq % chineseDirectMessages.length];
}

// ---------------------------------------------------------------------------
// 业务结果校验与统一统计记录
// ---------------------------------------------------------------------------

export function parseJSONSafe(res) {
  try {
    return res.json();
  } catch {
    return null;
  }
}

// 校验 Feed 列表：数组合法、元素含 id 与正文、ID 严格降序且无重复。
export function validateFeedPage(body, allowEmpty = false) {
  if (!body || !Array.isArray(body.posts)) {
    return { ok: false, reason: '响应缺少 posts 数组' };
  }
  const posts = body.posts;
  if (!allowEmpty && posts.length === 0) {
    return { ok: false, reason: '关注流返回空列表' };
  }
  let prevID = null;
  const seen = new Set();
  for (let i = 0; i < posts.length; i++) {
    const p = posts[i];
    if (!p || typeof p.id !== 'number' || p.id <= 0 || typeof p.handle !== 'string') {
      return { ok: false, reason: `第 ${i} 条帖子结构无效` };
    }
    if (seen.has(p.id)) {
      return { ok: false, reason: `存在重复帖子 ID=${p.id}` };
    }
    if (prevID !== null && p.id >= prevID) {
      return { ok: false, reason: `帖子未按 ID 严格降序 (${prevID} -> ${p.id})` };
    }
    seen.add(p.id);
    prevID = p.id;
  }
  return { ok: true, posts, lastID: prevID };
}

// 校验两页游标翻页：无重叠、严格延续降序。
export function validatePaginationPair(page1Posts, page2Body) {
  const v2 = validateFeedPage(page2Body, true);
  if (!v2.ok) return v2;
  if (v2.posts.length === 0 || page1Posts.length === 0) {
    return { ok: true };
  }
  const page1Last = page1Posts[page1Posts.length - 1].id;
  const page2First = v2.posts[0].id;
  if (page2First >= page1Last) {
    return { ok: false, reason: `翻页出现重复或乱序 (${page1Last} -> ${page2First})` };
  }
  return { ok: true };
}

// 统一执行中文断言并将稳态请求归类到自定义指标，严格区分成功延迟与限流/失败延迟。
export function recordResult(res, checkMap, extraTrend = null) {
  const warmup = isWarmup();
  const isTimeout = res.status === 0 || res.error_code === 1050;
  const isRateLimited = res.status === 429;
  const isServerError = res.status >= 500;

  let passed = true;
  if (!warmup) {
    passed = check(res, checkMap);
    const ok = passed && !isTimeout && !isRateLimited && !isServerError;
    bizRequests.add(1);
    if (res.timings && typeof res.timings.duration === 'number') {
      bizLatency.add(res.timings.duration);
      if (isRateLimited) {
        bizRateLimitLatency.add(res.timings.duration);
      } else if (ok) {
        bizSuccessLatency.add(res.timings.duration);
        if (extraTrend) {
          extraTrend.add(res.timings.duration);
        }
      }
    }
    if (isTimeout) {
      bizTimeouts.add(1);
    } else if (isRateLimited) {
      bizRateLimited.add(1);
    } else if (isServerError) {
      bizServerErrors.add(1);
    } else if (!passed) {
      bizValidationFailed.add(1);
    }
    bizSuccess.add(ok);
  }
  return passed;
}
