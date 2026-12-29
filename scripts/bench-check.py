"""核对运行中的容器边界。只读 docker inspect，不输出环境变量或凭据。"""
import json
import sys
import time
from pathlib import Path
from urllib.request import ProxyHandler, build_opener

ports = {"nginx": ("8080/tcp", "18080"), "prometheus": ("9090/tcp", "19090"),
         "grafana": ("3000/tcp", "13000")}
volumes = {"ops": "opsdata", "bench-postgres": "pgdata", "replica": "replicadata", "minio": "miniodata",
           "rabbitmq": "mqdata", "grafana": "grafanadata", "prometheus": "promdata"}


def require(ok, message):
    if not ok:
        sys.exit("压测隔离检查失败，" + message)


threshold = None
if "--dataset" in sys.argv:
    summary = Path(".bench/seed/latest.json")
    require(summary.is_file(), "缺少中文 Seed 摘要，无法核实场景数据")
    threshold = int(json.loads(summary.read_text(encoding="utf-8"))["big_threshold"])

services = []
targets = set()
for container in json.load(sys.stdin):
    labels = container["Config"]["Labels"]
    service = labels["com.docker.compose.service"]
    services.append(service)
    require(labels["com.docker.compose.project"] == "feed_bench", service + " 项目名不符")
    state = container["State"]
    require(state["Running"] and state.get("Health", {}).get("Status", "healthy") == "healthy",
            service + " 未就绪")
    expected = {"feed_bench_default"}
    if service == "ops":
        expected.add("feed_bench_control")
    bindings = {}
    if service in ports:
        expected.add("feed_bench_local")
        port, host = ports[service]
        bindings[port] = [{"HostIp": "127.0.0.1", "HostPort": host}]
    require(set(container["NetworkSettings"]["Networks"]) == expected, service + " 网络不符")
    require((container["HostConfig"]["PortBindings"] or {}) == bindings, service + " 端口不符")
    if service in ("api", "worker"):
        if threshold is not None:
            require(f"BIG_ACCOUNT={threshold}" in container["Config"]["Env"],
                    f"{service} 的 BIG_ACCOUNT 与 Seed 的大 V 阈值 {threshold} 不一致")
        ip = container["NetworkSettings"]["Networks"]["feed_bench_default"]["IPAddress"]
        port = "9081" if service == "api" else "9101"
        targets.add((service, ip + ":" + port))
    mounted = {m["Name"] for m in container["Mounts"] if m["Type"] == "volume"}
    require(mounted == ({"feed_bench_" + volumes[service]} if service in volumes else set()),
            service + " 数据卷不符")
    require(not any(m["RW"] and m["Type"] == "bind" for m in container["Mounts"]),
            service + " 存在可写目录挂载")

required = ["bench-postgres", "replica", "minio", "rabbitmq", "redis",
            "api", "api", "worker", "nginx", "prometheus", "grafana"]
if "ops" in services:
    required.append("ops")
require(sorted(services) == sorted(required), "常驻服务或副本数量不符")


# 重启后 up 查询可能还包含旧 IP。只接受当前容器对应的实际采集目标。
http = build_opener(ProxyHandler({}))
for attempt in range(15):
    with http.open("http://127.0.0.1:19090/api/v1/targets?state=active", timeout=5) as response:
        active = json.load(response)["data"]["activeTargets"]
    live = {(row["labels"]["job"], row["labels"]["instance"])
            for row in active if row["health"] == "up"}
    if live == targets:
        break
    time.sleep(2)
else:
    sys.exit("Prometheus 当前采集目标未全部就绪，请检查 API 和 Worker。")
