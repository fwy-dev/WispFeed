# 4.4 用 FFmpeg 生成封面，加快 MP4 起播

**上传成功后就可以发视频帖，正文可以为空。** 用户上传一段视频时，API 把原片存进 MinIO，再把处理任务交给 Worker。即使封面还没生成，关注者也能拿到原片地址。

## 从一次上传看事务边界

1. [上传服务](../internal/media/service.go) 先写原片。写入成功后，[Finish](../internal/media/repository.go) 在同一笔 PostgreSQL 事务中把记录改成 `ready`，并给视频插入一条 `video.process` 任务。任务只携带 `media_id`。入队失败时，状态更新也会回滚，上传服务按原有流程处理失败。
2. [Worker](../cmd/worker/main.go) 领取任务，[VideoHandler](../internal/media/video.go) 按 ID 查询原片，下载到独立临时目录。网络传输和 FFmpeg 执行期间都不持有数据库事务。任务结束时清理临时文件。
3. FFmpeg 将开头最多 12 帧等比缩小到长边不超过 640 像素，从中选一帧输出 JPEG。短到只有一帧的视频也能生成封面。Worker 将 JPEG 存入 MinIO，再填入 `cover_key`。
4. [MP4 解析器](../internal/media/inspect.go) 检查顶层数据块的顺序。如果索引在末尾，Worker 再生成优化版，校验通过后保存。[迁移 0011](../db/migrations/0011_video_playback.up.sql) 为视频增加了可空的 `playback_key` 和 `playback_size_bytes`，两列同时写入。已经适合起播的原片只生成封面。
5. [附件查询](../internal/posts/attachments.go) 直接读取处理结果。发帖响应、个人主页和 Feed 共用这套转换逻辑。用户刷新后就能看到新地址，数据库读副本可能稍晚更新。

## 起播与拖动有什么区别

MP4 里的 `moov` 包含播放器需要的轨道和采样索引，`mdat` 保存媒体数据。如果索引在文件末尾，播放器可能要额外请求尾部数据才能开始播放。

```text
原片      ftyp → mdat → moov
优化版    ftyp → moov → mdat
```

FFmpeg 用 `-map 0 -c copy -movflags +faststart` 重新封装，把索引前移，省去重新编码。视频编码、清晰度和音频编码保持原样。浏览器需要支持原有编码。这一阶段没有生成多档清晰度或 HLS。

拖动进度条时，浏览器通过 HTTP Range 获取指定字节。重新封装后，同一个字节位置对应的内容可能变化，因此原片地址始终返回原片，优化版使用独立地址。正在播放的客户端可以继续使用原地址。

## 客户端拿到什么

假设上传的附件 ID 是 18，发布请求可以只提交 `{"media_ids":[18]}`。处理完成后，响应中的一项可能如下。

```json
{
  "media_id": 18,
  "media_type": "video",
  "position": 0,
  "size_bytes": 876052,
  "url": "/media/18/playback",
  "cover_url": "/media/18/cover"
}
```

- 播放器直接使用 `url`，用可选的 `cover_url` 设置 `poster`。封面尚未生成时省略该字段。
- 没有优化版时，`url` 指向 `/media/18`。附件的 `size_bytes` 始终对应当前返回的文件，上传响应则保留原片大小。
- 三个地址都支持 GET、HEAD 和 Range。未发布的附件和不存在的文件版本都返回 404。MinIO 桶保持私有。
- 新上传的视频自动入队，既有视频保留原地址。需要优化的视频会多占一份 MP4 存储空间。

## 在 Linux 验证

```bash
# 在 WispFeed 仓库根目录执行
make minio
docker compose up -d --build --wait api worker nginx
docker compose exec worker ffmpeg -version
```

Docker 只有 Worker 镜像安装了 FFmpeg。调试本机 Go 进程时，先在 Linux 安装 FFmpeg，按 [4.2](media-upload.md) 启动依赖和 API，再开一个终端执行 `make worker`。两者使用相同的 MinIO 配置。

按 [4.2](media-upload.md) 上传 MP4 并按 [4.3](media-posts.md) 发布，随后检查主页返回的实际地址。下面以附件 18 为例。

```bash
base=http://localhost:8080
curl -fsS "$base/users/alice/posts"
curl -fsSI "$base/media/18/cover"
curl -fsS -D - -H 'Range: bytes=0-1023' "$base/media/18/playback" -o /dev/null
```

封面应返回 `image/jpeg`。分段请求应返回 `206 Partial Content` 和 `Content-Range`。若原片已适合起播，最后一条命令使用主页里返回的原片路径。

## 如果处理失败

任务默认有 48 秒处理时间，即 `JOB_TIMEOUT` 的 80%，为队列回收超时任务留出时间。失败时沿用队列退避重试，最多尝试 5 次。用 `make dead` 查看失败记录，修复原因后用 `make retry ID=7` 重试指定的任务 ID。封面已保存时重试会跳过提取步骤。每次尝试使用独立对象名，数据库只允许写入空字段，避免并发任务替换已公开的文件。

[集成测试](../internal/api/media_test.go) 覆盖单帧竖屏、先发帖后处理、先处理后发帖、FFmpeg 缺失和重试。以下命令需要本机 FFmpeg、测试 PostgreSQL 和 Redis，会清空 `feed_test` 业务表和 Redis 1 号库。

```bash
GIN_MODE=test go test -race -count=1 -p 1 -v ./internal/media ./internal/api -run 'TestVideo'
```
