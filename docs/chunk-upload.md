# 大文件分片上传、断点续传与分片校验

在保留小文件单次上传 `POST /media/upload` 的基础上，本节基于 **MinIO S3 Multipart Upload** 与 PostgreSQL 会话表实现跨实例分片上传与断点续传。

## 为什么不用本地磁盘合并分片

API 默认多实例部署在 Nginx 之后。分片直接通过 MinIO `NewMultipartUpload` / `PutObjectPart` / `CompleteMultipartUpload` 写入对象存储，会话与分片状态持久化在 [0018 迁移](../db/migrations/0018_chunk_uploads.up.sql) 的 `media_uploads` 和 `media_upload_parts` 中，任意请求落到任意 API 实例都能无缝续传与合并。

## 接口流程

| 步骤 | 接口 | 说明 |
| --- | --- | --- |
| 1. 初始化/续传 | `POST /uploads/init` | 提交 `filename`、`content_type`、`file_size`、`chunk_size`（默认 5 MiB，满足 S3 最小分片要求）与整文件 `file_sha256`。同用户同 `file_sha256` 已有未过期会话时返回 `200` + `resumed: true` 与 `uploaded_parts` |
| 2. 查询进度 | `GET /uploads/:id` | 返回当前已通过校验的分片号列表与会话状态 |
| 3. 上传分片 | `PUT /uploads/:id/parts/:part` | 请求头必传 `X-Chunk-SHA256`。服务端逐片校验精确字节长度与 SHA-256，校验通过才写入 MinIO 并记录 `etag` |
| 4. 合并生效 | `POST /uploads/:id/complete` | 校验全部分片齐全后在 MinIO 合并，随后对合并对象执行**整文件 SHA-256 校验**与**魔数/结构校验**（同单文件上传），通过后创建 `post_media` 并为 MP4 入队 FFmpeg 任务，返回与 `POST /media/upload` 一致的 `media_id` |
| 5. 取消上传 | `DELETE /uploads/:id` | 中止未完成的 MinIO Multipart 会话并标记 `aborted` |

## 前端自动切换

[upload.ts](../web/src/lib/upload.ts) 对大于 5 MiB 的文件自动走分片上传链路：使用 Web Crypto 计算整文件与每片 SHA-256，支持断点续传跳过已传分片、401 自动刷新 JWT 重试和实时进度条展示；小于等于 5 MiB 的文件沿用单次 XHR 上传。

## 运行测试

```bash
go test -race -p 1 ./internal/api -run '^TestChunkUploadResumeChecksumAndPublish$'
```
