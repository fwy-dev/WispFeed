# feed 前端

React 和 TypeScript 负责界面，Vite 负责开发与构建。完整启动步骤见[项目说明](../README.md)。

- 在项目根目录运行 `make up` 时会按需生成 `web/dist`。运行 `make web` 可强制重建。Nginx 在 8088 端口提供页面。
- 运行 `make web-dev` 开启本地开发服务。Vite 将 `/api/` 和 `/media/` 转发给 8080 端口的网关。
- 在 `web` 目录运行 `npm test -- --run`、`npm run lint` 和 `npm run build` 验证代码。

界面使用简体中文。接口保留原来的响应格式，通用报错在 [messages.ts](src/lib/messages.ts) 中转换为中文。用户名、动态正文和评论按原文展示。

## 代码入口

| 文件或目录 | 职责 |
| --- | --- |
| [main.tsx](src/main.tsx) 和 [routes.tsx](src/routes.tsx) | 查询缓存、鉴权跳转和页面路由 |
| [lib](src/lib) | 登录会话、HTTP 请求、文件上传、事件流解析和提示 |
| [components](src/components) | 导航、主题、头像和通用组件 |
| [features/feed](src/features/feed) | 发帖、[混合推荐与去重](../docs/recommendation.md)、媒体展示、分页、点赞和删除 |
| [features/profile](src/features/profile) | 个人主页、关注和推荐 |
| [features/live](src/features/live) | 断线重连、新帖提示和未读计数 |
| [features/notifications](src/features/notifications) | 通知列表与已读位置 |

首页与个人主页共享帖子展示组件。点赞先更新缓存，失败时回滚。删帖经作者确认和服务端校验后，刷新帖子列表、个人资料、通知和未读计数。详见[媒体发布](../docs/media-web.md)和[媒体回收](../docs/media-lifecycle.md)。
