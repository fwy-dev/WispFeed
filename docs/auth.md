# 5.1 用户、登录会话和 bcrypt

这里介绍 5.1 准备的数据库和密码函数。注册、登录和令牌验签的调用链见 [5.2](jwt.md)。

## 从一个账号看表结构

假设 alice 分别在手机和电脑上登录。两次登录共用一行 `users`，各自建立一行 `user_sessions`，通过 `user_id` 关联到 `users.id`。以后只退出手机时，给手机对应的会话填写 `revoked_at` 即可。

| 字段 | 用途 |
| --- | --- |
| `users.handle` | 复用已有的唯一用户名，沿用 3 到 20 位小写字母、数字和下划线的规则 |
| `users.password_hash` | 保存 bcrypt 哈希。未设置密码的历史账号只能保留资料，不能登录 |
| `users.status` | 正常为 `active`，封禁为 `banned` |
| `user_sessions.refresh_token_hash` | 存放随机刷新令牌的 SHA-256 摘要，唯一且长度为 32 字节 |
| `user_sessions.created_at / expires_at / revoked_at` | 分别记录创建、到期和撤销时间 |

[0013](../db/migrations/0013_auth.up.sql) 引入密码和会话表。[0014](../db/migrations/0014_password_only.up.sql) 移除了旧登录密钥，保留用户 ID、帖子和关注关系。

## 从代码看校验过程

1. 注册时调用 [HashPassword](../internal/auth/password.go)，保存返回的完整哈希。bcrypt 的计算成本设为 12，每次独立生成盐，所以相同密码的两次结果通常不同。
2. 登录时按用户名查账号，再调用 `CheckPassword(已保存的哈希, 输入的密码)`。空白密码会被拒绝，其余密码保留首尾空格。[Go bcrypt](https://pkg.go.dev/golang.org/x/crypto/bcrypt#GenerateFromPassword) 的上限是 72 字节，注册与校验都按字节检查，超长直接拒绝。
3. 刷新时将先按令牌摘要查会话，再检查用户状态和 [Session.ActiveAt](../internal/auth/session.go)。创建时刻生效，到期时刻失效，已撤销的会话直接拒绝。判断到期无需等待定时清理。

## 运行测试

仅测试密码函数时无需启动数据库。

```bash
go test ./internal/auth -run '^TestPassword(Limits)?$' -count=1
```

启动本地 PostgreSQL 和 Redis 后可验证账号、会话和本地验签。测试会清空专用库 `feed_test`，不同包串行执行。

```bash
go test -p 1 -count=1 ./internal/auth ./internal/users
```
