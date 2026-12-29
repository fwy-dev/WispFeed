# 编译两个 Go 程序，运行镜像不保留编译环境
FROM golang:1.26.5-alpine AS build
WORKDIR /src

# 先复制依赖清单，便于缓存模块
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/api ./cmd/worker

# 只有后台任务需要 FFmpeg，使用非特权账号解码
FROM alpine:3.23 AS worker
RUN apk add --no-cache ca-certificates ffmpeg
COPY --from=build /out/worker /worker
USER 65532:65532
ENTRYPOINT ["/worker"]

# 一次性压测工具不进入 API 和 Worker 镜像；附带 FFmpeg 以支持真实短视频上传与封面抽帧。
FROM build AS bench-build
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/seed ./cmd/loadtokens

FROM alpine:3.23 AS bench-tools
RUN apk add --no-cache ca-certificates ffmpeg
COPY --from=bench-build /out/seed /out/loadtokens /

# 仅内部网络可达的受控运维执行器（含 seed、loadtokens、k6 与中文压测脚本）。
FROM build AS ops-build
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/ops ./cmd/seed ./cmd/loadtokens

FROM grafana/k6:2.4.0 AS k6-bin

FROM alpine:3.23 AS ops
RUN apk add --no-cache ca-certificates ffmpeg && \
    mkdir -p /ops-data/load /ops-data/seed-out /ops-data/results/ops && \
    chown -R 65532:65532 /ops-data && \
    ln -s /ops-data/load /load && \
    ln -s /ops-data/seed-out /seed-out && \
    ln -s /ops-data/results /results
COPY --from=k6-bin /usr/bin/k6 /usr/bin/k6
COPY --from=ops-build /out/ops /out/seed /out/loadtokens /
COPY deploy/bench /scripts
USER 65532:65532
ENTRYPOINT ["/ops"]

# 公开接口使用精简镜像
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/api /api
ENTRYPOINT ["/api"]
