"""隔离压测业务结果一致性核对、资源汇总与分模式中文报告生成工具。"""
import json
import pathlib
import sys
from datetime import datetime, timezone


def fmt(v, digits=1):
    if v is None:
        return "--"
    try:
        return f"{float(v):.{digits}f}"
    except (TypeError, ValueError):
        return "--"


def results_base(subdir=""):
    base = pathlib.Path(".bench/results")
    return base / subdir if subdir else base


def cmd_verify(args):
    if len(args) < 1:
        sys.exit("usage: bench-verify.py verify <verify_payload.json> [run_id] [subdir]")
    payload = json.loads(pathlib.Path(args[0]).read_text(encoding="utf-8"))
    run_id = args[1] if len(args) > 1 else ""
    subdir = args[2] if len(args) > 2 else ""

    checks = [
        ("点赞总数与明细一致（含增量合并）", payload["likes_mismatch"] == 0,
         f"不一致帖子={payload['likes_mismatch']}，待合并 like_deltas={payload['pending_like_deltas']}"),
        ("评论数与回复数计数一致",
         payload["comments_mismatch"] == 0 and payload["replies_mismatch"] == 0,
         f"帖子评论数不一致={payload['comments_mismatch']}，根评论回复数不一致={payload['replies_mismatch']}"),
        ("发帖幂等去重无重复",
         payload["duplicate_idempotency"] == 0,
         f"重复 (user_id, client_request_id)={payload['duplicate_idempotency']}"),
        ("Worker 队列与任务消化正常",
         payload["jobs_dead"] == 0 and payload["jobs_waiting"] == 0 and payload["jobs_running"] == 0
         and payload["pending_like_deltas"] == 0 and payload["mq_messages"] == 0,
         f"jobs(waiting={payload['jobs_waiting']}, running={payload['jobs_running']}, dead={payload['jobs_dead']})，MQ 积压={payload['mq_messages']}"),
        ("私信权限并发一致（非互关每方向 <= 1 条）",
         payload["dm_stranger_violations"] == 0,
         f"越权方向数={payload['dm_stranger_violations']}"),
    ]

    if run_id:
        rdir = results_base(subdir)
        json_path = rdir / f"{run_id}.json"
        md_path = rdir / f"{run_id}.md"
        if not json_path.is_file() or not md_path.is_file():
            sys.exit("未生成本轮 k6 报告，无法核对业务断言")
        data = json.loads(json_path.read_text(encoding="utf-8"))
        errors = data["errors"]
        healthy = (data["success_requests"] > 0 and errors["validation_failed"] == 0
                   and errors["server_errors"] == 0 and errors["timeouts"] == 0)
        checks.append(("稳态业务断言", healthy,
                       f"成功请求={data['success_requests']}/{data['requests']}，业务校验失败={errors['validation_failed']}，"
                       f"服务端错误={errors['server_errors']}，超时={errors['timeouts']}"))

    all_ok = all(ok for _, ok, _ in checks)
    print("\n=== 业务结果一致性核对 ===")
    for title, ok, detail in checks:
        mark = "PASS" if ok else "FAIL"
        print(f"  [{mark}] {title}：{detail}")

    resources = payload.get("resources") or []
    if resources:
        print("\n=== 容器资源采样（峰值 / 末次）===")
        for r in resources:
            print(f"  {r['name']:<32} CPU峰值={r['max_cpu']:5.1f}%  内存={r['mem_usage']}")

    summary_obj = {
        "all_passed": all_ok,
        "checked_at": datetime.now(timezone.utc).isoformat(),
        "checks": [{"name": t, "passed": ok, "detail": d} for t, ok, d in checks],
        "raw": payload,
    }

    if run_id:
        data["business_verification"] = summary_obj
        json_path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        lines = [
            "",
            "## 业务结果一致性核对",
            "",
            "| 检查项 | 结论 | 详情 |",
            "| --- | --- | --- |",
        ]
        for title, ok, detail in checks:
            lines.append(f"| {title} | {'通过' if ok else '失败'} | {detail} |")
        if resources:
            lines.extend([
                "",
                "## 容器资源占用采样",
                "",
                "| 容器 | CPU 峰值 (%) | 内存占用 |",
                "| --- | ---: | --- |",
            ])
            for r in resources:
                lines.append(f"| `{r['name']}` | {r['max_cpu']:.1f}% | {r['mem_usage']} |")
        lines.append("")
        with md_path.open("a", encoding="utf-8") as fh:
            fh.write("\n".join(lines))

    if not all_ok:
        sys.exit(2)


def print_scenario_line(d):
    ms = d.get("ms") or {}
    errs = d.get("errors") or {}
    bv = d.get("business_verification")
    bv_str = "未核对" if not bv else ("通过" if bv.get("all_passed") else "失败")
    warn = " [触发限流]" if d.get("distorted_by_rate_limit") else ""
    print(
        f"  {d.get('time', '')}  {d['scenario_id']:<10} {d.get('scenario_name', '')}  "
        f"请求={d.get('requests', 0)}  成功吞吐={fmt(d.get('success_rps'))} req/s  "
        f"成功率={fmt(d.get('business_success_rate'), 2)}%  "
        f"成功P50/P95/P99={fmt(ms.get('med'))}/{fmt(ms.get('p(95)'))}/{fmt(ms.get('p(99)'))} ms  "
        f"429={errs.get('rate_limited', 0)}  5xx={errs.get('server_errors', 0)}  "
        f"业务核对={bv_str}{warn}"
    )


def cmd_report():
    root = pathlib.Path(".bench/results")
    protected_files = sorted((root / "protected").glob("*.json")) if (root / "protected").exists() else []
    capacity_files = sorted((root / "capacity").glob("*.json")) if (root / "capacity").exists() else []
    basic_files = sorted(root.glob("*.json")) if root.exists() else []

    if not protected_files and not capacity_files and not basic_files:
        sys.exit("暂无结果，请先执行 make bench-smoke 或 make bench-run。")

    if protected_files:
        print("=== 一、系统保护能力（protected · 保留默认限流）===")
        for f in protected_files:
            print_scenario_line(json.loads(f.read_text(encoding="utf-8")))

    if capacity_files:
        print("\n=== 二、隔离业务处理能力（capacity · 放宽限流）===")
        for f in capacity_files:
            print_scenario_line(json.loads(f.read_text(encoding="utf-8")))

    if basic_files:
        print("\n=== 三、基础连通性与旧版结果 ===")
        for f in basic_files:
            d = json.loads(f.read_text(encoding="utf-8"))
            if "scenario_id" in d:
                print_scenario_line(d)
            else:
                print(
                    " ",
                    d.get("time"),
                    d.get("mode"),
                    "请求数",
                    d.get("requests"),
                    "失败",
                    d.get("failed"),
                    "断言通过率",
                    d.get("checks"),
                    "耗时(ms)",
                    d.get("ms"),
                )


def cmd_ladder_summary(args):
    if len(args) < 3:
        sys.exit("usage: bench-verify.py ladder-summary <subdir> <out.md> <run_id...>")
    subdir = args[0]
    out_path = pathlib.Path(args[1])
    run_ids = args[2:]
    rdir = results_base(subdir)

    rows = []
    title_scenario = ""
    dataset_desc = ""
    limit_desc = subdir
    for rid in run_ids:
        p = rdir / f"{rid}.json"
        if not p.exists():
            continue
        d = json.loads(p.read_text(encoding="utf-8"))
        title_scenario = f"{d.get('scenario_id', '')} {d.get('scenario_name', '')}".strip()
        if d.get("limit_desc"):
            limit_desc = d["limit_desc"]
        ds = d.get("dataset") or {}
        if ds:
            dataset_desc = f"{ds.get('users', '?')} 用户 / {ds.get('posts', '?')} 帖子 ({ds.get('scale', '')})"
        rows.append(d)

    if not rows:
        sys.exit("未找到任何阶梯压测 JSON 结果。")

    lines = [
        f"# 阶梯压测汇总报告（{title_scenario}）",
        "",
        f"- **生成时间（UTC）**：{datetime.now(timezone.utc).isoformat()}",
        f"- **限流模式**：{limit_desc}（`{subdir}`）",
        f"- **测试数据**：{dataset_desc}",
        "",
        "| 目标速率 (次迭代/秒) | 请求总数 | 成功吞吐 (req/s) | 业务成功率 | 成功 P50 (ms) | 成功 P95 (ms) | 成功 P99 (ms) | 429 限流 | 5xx | 校验失败 | 业务核对 |",
        "| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |",
    ]
    for d in rows:
        cfg = d.get("config") or {}
        ms = d.get("ms") or {}
        errs = d.get("errors") or {}
        bv = d.get("business_verification")
        bv_str = "通过" if (bv and bv.get("all_passed")) else ("失败" if bv else "--")
        lines.append(
            f"| {cfg.get('rate', '--')} | {d.get('requests', 0)} | {fmt(d.get('success_rps'))} | "
            f"{fmt(d.get('business_success_rate'), 2)}% | {fmt(ms.get('med'))} | {fmt(ms.get('p(95)'))} | "
            f"{fmt(ms.get('p(99)'))} | {errs.get('rate_limited', 0)} | {errs.get('server_errors', 0)} | "
            f"{errs.get('validation_failed', 0)} | {bv_str} |"
        )
    lines.append("")
    text = "\n".join(lines)
    out_path.write_text(text, encoding="utf-8")
    print("\n" + text)
    print(f"阶梯汇总报告已保存：{out_path}")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit("missing subcommand: verify | report | ladder-summary")
    sub = sys.argv[1]
    if sub == "verify":
        cmd_verify(sys.argv[2:])
    elif sub == "report":
        cmd_report()
    elif sub == "ladder-summary":
        cmd_ladder_summary(sys.argv[2:])
    else:
        sys.exit(f"unknown subcommand: {sub}")
