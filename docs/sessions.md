# 5.3 Refresh Token、自动续期、退出与封禁

在 [5.2](jwt.md) 的基础上，访问令牌继续保持 15 分钟短效并做本地验签，登录态续期、单端/全端退出和账号封禁统一落到 [5.1 的会话表](auth.md)。

## 接口一览

| 请求 | 输入 | 成功结果 |
| --- | --- | --- |
| `POST /users` / `POST /login` | `handle`、`password` | 201 / 200，返回 `id`、`handle`、`token`、`expires_at`、`refresh_token`、`refresh_expires_at` |
| `POST /refresh` | `refresh_token` | 200，轮换为新的 `refresh_token` 并顺延 7 天有效期，同时签发新的 15 分钟 JWT |
| `POST /logout` | `refresh_token` | 204，仅撤销该刷新令牌对应的单条会话（幂等，不要求访问令牌未过期） |
| `POST /logout/all` | `Authorization: Bearer <token>` | 204，撤销当前账号在所有设备上的全部活跃会话 |

以上返回或操作凭据的接口均附带 `Cache-Control: no-store`。`/users`、`/login`、`/refresh`、`/logout` 共用按来源 IP 的独立限流器。

## 轮换、自动续期与并发安全

1. 注册和登录调用 [NewRefreshToken](../internal/auth/session.go) 生成 32 字节随机刷新令牌，数据库只保存其 SHA-256 摘要，原始值只返回给客户端。
2. `POST /refresh` 在主库事务内通过 `SELECT ... FOR UPDATE` 锁定旧会话，先检查 [Session.ActiveAt](../internal/auth/session.go) 和账号 `status = 'active'`，再将旧会话标记 `revoked_at` 并插入新会话（到期时间顺延 `now + 7 天`）。
3. 同一刷新令牌只能成功轮换一次。并发重复提交时，行锁保证只有一个请求成功，其余请求收到 401。

## 退出与封禁

[管理后台](admin.md)支持封禁与解封。登录后的业务写入会在主库复核账号状态，封禁中的账号即使持有有效 JWT 也不能发布、评论或发私信。已有访问令牌在普通读取时仍可使用至到期。

- **单端退出**：`POST /logout` 只撤销提交的 `refresh_token` 对应的会话，不影响同一账号在其他设备上的会话。
- **全端退出**：`POST /logout/all` 撤销该 `user_id` 下包括本机在内的全部刷新会话。已签发的访问 JWT 在到期前仍可通过验签，最长 15 分钟。前端先确认操作，清除本机会话后请求服务端。网络或接口失败时会提示其他设备的退出结果未得到确认。
- **封禁与解封**：`users.Service.Ban` 在同一事务中把 `users.status` 更新为 `banned` 并撤销全部活跃会话。封禁立即阻止后续 `POST /login` 与 `POST /refresh`；即使仅在数据库中修改 `status`，刷新路径也会校验账号状态并拒绝续期。调用 `Unban` 恢复正常状态后，旧刷新会话不会恢复。未过期的访问令牌可以重新写入，到期后需重新登录。

## 运行测试

```bash
go test -race -p 1 ./internal/auth ./internal/users ./internal/api -run 'Test(RefreshTokenGeneration|RefreshRenewalLogoutAndBan|PasswordLogin|RefreshLogoutAndBanRoutes|CredentialLimit)$'
```
