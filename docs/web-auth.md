# 5.5 前端注册登录、自动刷新与登录状态管理

本节将前端对接 [5.3 的刷新与退出接口](sessions.md) 和 [5.4 的游客浏览接口](soft-auth.md)，建立响应式的登录状态管理与无感自动续期。

## 会话存储与响应式状态

- [session.ts](../web/src/lib/session.ts) 在 `localStorage` 中保存 `handle`、`token`、`expires_at`、`refresh_token` 和 `refresh_expires_at`，并通过 `useSyncExternalStore` 提供 `useSession()` Hook。
- 监听浏览器 `storage` 事件，同一浏览器多个标签页的登录、自动刷新或退出实时同步。
- [main.tsx](../web/src/main.tsx) 仅在 `session.handle` 变化（登录、退出、切换账号）时清空 TanStack Query 缓存；后台静默轮换令牌不会导致界面闪烁或丢失浏览位置。

## 自动续期与账号切换

1. [会话存储](../web/src/lib/session.ts)在令牌距到期不到 60 秒时尝试刷新。**同一个标签页、同一个刷新令牌**的并发请求共享一次 Promise。跨标签页通过 `storage` 同步结果，仍有可能同时发起刷新。
2. [普通请求](../web/src/lib/api.ts)对 401 最多刷新重试一次，对 429 最多等待重试两次。等待、刷新和响应期间若用户名改变，就停止处理旧账号的请求。刷新结果写回前还需核对原刷新令牌，避免退出后被迟到的响应重新登录。
3. [文件上传](../web/src/lib/upload.ts)在计算摘要、发送后续分片、完成上传和 XHR 重试前核对发起账号。切换账号时可能已经发出部分内容，未认领的文件按[草稿生命周期](media-lifecycle.md)回收。
4. [实时连接](../web/src/lib/stream.ts)重连时携带 `Last-Event-ID`。[事件处理](../web/src/features/live/useLive.ts)在连接恢复和收到通知时重新同步未读数，覆盖同一通知 ID 的原地聚合。
5. 刷新失败返回 401 或 403 时，只清除发起这次刷新的会话。网络抖动时仍可沿用同账号尚未过期的访问令牌。

## 游客浏览与退出体验

- 未登录访问 `/` 直接进入全站最新流 [Explore.tsx](../web/src/features/feed/Explore.tsx)，侧栏展示热门账号推荐与登录/注册入口；也可直接访问 `/explore` 与 `/u/:handle`。
- 游客点击点赞、关注或访问 `/notifications` 时自动跳转 `/welcome?next=...`，登录或注册成功后跳回原页面。
- [Settings.tsx](../web/src/components/Settings.tsx) 提供单端退出（`POST /api/logout`）与全端退出（`POST /api/logout/all`）。

## 运行测试

```bash
cd web
npm test -- --run
npm run lint
npm run build
```
