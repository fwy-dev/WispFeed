# 4.5 在浏览器发布和查看图片、视频

这一步把 [MinIO 上传](media-upload.md)、[发帖及查询](media-posts.md) 和 [FFmpeg 处理](video.md) 串在一起。Feed 和个人主页使用同一个 [PostItem](../web/src/features/feed/PostItem.tsx)，两处的展示和点赞逻辑一致。

## 在 Linux 运行

```bash
# 在 WispFeed 仓库根目录执行
make minio
make web
docker compose up -d --build --wait api worker nginx
```

打开 <http://localhost:8088>，创建一个账号或用用户名和密码登录。开发时可以再开一个终端运行 `make web-dev`，在 <http://localhost:5173> 使用热更新。

1. 在首页点击「图片或视频」，可多选或用「继续添加」追加。图片支持 JPEG、PNG、GIF，每张最多 10 MiB。视频支持 MP4，每段最多 100 MiB。
2. 点击缩略图预览，用上下箭头调整发布顺序，点 × 移除。正文可以留空，最多 280 个字符。没有附件时必须填写非空白正文。
3. 点击「发布」。成功后用「去个人主页查看」查看自己的帖子。首页的「关注」展示关注账号的帖子，可以在另一浏览器会话中注册第二个账号，先关注作者，再收取新帖。
4. 点击小图切换附件，点击大图放大，按 Esc 关闭。视频使用浏览器播放器，支持播放、暂停和拖动进度条。

## 跟着一条混排帖子读代码

假设先选了图片和视频，又把视频上移到第一位。

| 阶段 | 发生了什么 |
| --- | --- |
| 选择 | [DraftMedia](../web/src/features/feed/DraftMedia.tsx) 为每个本地文件创建临时预览地址。排序使用稳定的本地 key，移除或离开页面时释放地址。 |
| 点击「发布」 | [Composer](../web/src/features/feed/Composer.tsx) 按当前顺序逐个调用 [upload](../web/src/lib/upload.ts)。每次用 FormData 的 `file` 字段上传一份文件，用 XMLHttpRequest 监听真实上传进度。 |
| 绑定附件 | 假设视频和图片依次返回 18 和 24，前端向 `POST /api/posts` 发送 `{"body":"","media_ids":[18,24],"client_request_id":"draft-1"}`（编号为示例）。服务端在一个事务中绑定附件并创建分发任务。 |
| 查询 | [PostMedia](../web/src/features/feed/PostMedia.tsx) 按服务端顺序展示附件，只有选中的视频创建播放器。已有封面时用 `cover_url` 作为 poster，没有时从 `url` 加载视频元数据。 |
| 后台处理 | 视频上传成功后即可发布。Worker 随后生成封面，必要时生成起播优化版。重新查询帖子可拿到更新后的地址。 |

**失败后怎样恢复？** 如果视频已上传、图片上传失败，草稿会保留视频 ID。再次点击「发布」 时只上传图片。若文件上传成功但发布响应丢失，直接重试会复用附件 ID 和[发布请求编号](media-posts.md#发布重试)。若服务端已经提交，返回的 200 也会按发布成功处理。修改正文、增删或重排附件都会换编号，改稿前先到个人主页确认上一份是否已发布。点击「取消」 可中断当前上传，不会提交不完整的帖子。

草稿保存在当前页面内存中。刷新或离开后需要重新选择文件。明确移除已上传的草稿会请求回收。离开页面后仍未发布的文件由[后台定时清理](media-lifecycle.md)。媒体解码依赖浏览器对原编码的支持，已发布的文件加载失败时会提供下载链接。

## 测试

```bash
cd web
npm test -- --run
npm run lint
npm run build
```

[媒体组件测试](../web/src/features/feed/media.test.tsx) 覆盖无正文发布、字符和文件大小限制、排序、取消、重试、封面和原片回退。浏览器联调时还可以在开发者工具 Network 中检查请求顺序，确认选择文件时没有上传，点击「发布」 后每个文件对应一次上传，最后只创建一条帖子。
