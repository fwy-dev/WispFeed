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

# 公开接口使用精简镜像
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/api /api
ENTRYPOINT ["/api"]
