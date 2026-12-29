# 5.4 SoftJWTAuth、游客浏览与个性化数据

本节为公开内容接口引入统一的 `SoftJWTAuth` 中间件，使未登录游客可以浏览全站最新帖子、单帖详情、公开主页和热门账号推荐，而已登录用户访问同一接口时自动获得个性化状态。

## SoftJWTAuth 规则

1. **无 `Authorization` 请求头**：放行请求，`users.ID(ctx) == 0`（游客身份）。
2. **携带有效 `Bearer <jwt>`**：走本地 JWT 验签，在请求上下文写入用户 ID 和到期截止时间。
3. **携带非法或过期 `Authorization`**：直接返回 `401 Unauthorized`，**不静默降级为游客**，这样前端收到 401 时能够明确触发 `POST /refresh` 续期。
4. 所有经过 `SoftJWTAuth` 的响应都会添加 `Vary: Authorization`，避免代理缓存将登录态的个性化结果误发给其他访问者。

## 游客浏览与个性化对照

| 接口 | 游客（无令牌） | 已登录（有效 JWT） |
| --- | --- | --- |
| `GET /explore` | 全站最新帖子与媒体附件，支持游标分页，`liked: false` | 同样分页结果，返回当前用户真实的 `liked` 状态（并遵循写后读主库） |
| `GET /posts/:id` | 单条帖子详情与附件，`liked: false` | 返回当前用户真实的 `liked` 状态 |
| `GET /suggestions` | 仅推荐正常账号，按粉丝数降序、同分按用户 ID 升序取前 3 位 | 先排除自己和已关注账号，再按相同规则取前 3 位 |
| `GET /users/:handle` | 公开资料与统计，`followed_by_me: false` | 返回当前用户真实的 `followed_by_me` 状态 |
| `GET /users/:handle/posts` | 作者帖子分页与附件，`liked: false` | 返回当前用户真实的 `liked` 状态 |

私有端点（`GET /me`、`GET /feed`、`GET /notifications`、`GET /live`、`POST /logout/all` 及全部写接口）继续由强鉴权 `Handler.Auth` 保护，未登录一律返回 401。

## 运行测试

```bash
go test -race -p 1 ./internal/users ./internal/api -run 'Test(SoftJWTAuth|Profiles|PublicAPI|SoftJWTAuthGuestAndPersonalized)$'
```
