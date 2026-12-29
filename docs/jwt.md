# 5.2 从密码登录到 JWT 本地验签

## 先走一遍请求

在 Linux 项目目录按 [README](../README.md) 启动服务。用户名继续使用 `handle`，允许 3 到 20 位小写字母、数字和下划线。密码保留首尾空格，拒绝全空白和超过 72 字节的输入。

| 请求 | 输入 | 成功结果 |
| --- | --- | --- |
| `POST /users` | `handle`、`password` | 201，创建账号并签发 JWT |
| `POST /login` | `handle`、`password` | 200，签发 JWT |
| `GET /me` | `Authorization: Bearer <token>` | 200，返回当前账号的 ID 和用户名 |

下面的命令用临时密码注册一个本地演示账号，重新登录，再用登录返回的令牌请求个人信息。也可以在 [feed.http](../requests/feed.http) 中逐条执行。

```bash
base=http://localhost:8080
handle="demo$(date +%s)"
password=$(openssl rand -hex 16)
body=$(printf '{"handle":"%s","password":"%s"}' "$handle" "$password")
post() {
  printf '%s' "$body" | curl -fsS -H 'Content-Type: application/json' --data-binary @- "$base/$1"
}
post users >/dev/null
token=$(post login | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')
curl -fsS "$base/me" -H "Authorization: Bearer $token"
unset password body token
```

注册和登录返回 `id`、`handle`、`token`、`expires_at`。注册输入非法返回 400，用户名重复返回 409。登录时账号不存在、密码不匹配或已被封禁均返回 401。注册和登录共用独立的 IP 限流额度，超限返回 429。

## 对照三层代码

1. [路由](../internal/api/router.go)把注册和登录交给 [Handler](../internal/users/handler.go)。Handler 解码 JSON，选择成功状态码，设置 `Cache-Control: no-store`。
2. [Service](../internal/users/service.go) 在注册时用 bcrypt 生成密码哈希。登录时由 [Repository](../internal/users/repository.go) 按用户名从主库取回账号，Service 校验密码和账号状态。两条路径最终调用同一个签发函数。
3. [Tokens.Issue](../internal/auth/jwt.go) 把用户 ID 放在 `sub`，写入签发方 `iss`、受众 `aud`、签发时间 `iat` 和到期时间 `exp`。JWT 有效期为 15 分钟。令牌内容可被读取，不能放入密码、密码哈希或签名密钥。
4. 后续请求经过 `Handler.Auth → Service.Authenticate → Tokens.Verify`。验证器固定使用 HS256，校验签名、签发方、受众、时间和用户 ID。中间件把身份和截止时间传入请求上下文，实时事件流也会在到期时结束。

**本地验签省掉的是凭据查询。** 例如 `GET /me` 验签之后仍会查询账号资料，限流也可能访问 Redis。可以读 [TestLocalAuth](../internal/users/users_test.go) 看中间件如何在没有仓库和缓存时工作。

## 密钥与升级

- `make .env.jwt` 用 OpenSSL 生成 32 字节随机数并以十六进制写入本机文件，已有文件会保留。Compose 的 API 实例共享该文件。直接运行二进制时需提供环境变量 `JWT_SECRET`。密钥缺失或少于 32 字节，API 会在迁移前停止启动。更换密钥会让原 JWT 无法通过新密钥验签。参阅 [RFC 7518 §3.2](https://www.rfc-editor.org/rfc/rfc7518.html#section-3.2) 和 [Go JWT 的算法限制](https://pkg.go.dev/github.com/golang-jwt/jwt/v5#WithValidMethods)。
- [0014 迁移](../db/migrations/0014_password_only.up.sql)删除旧密钥摘要。已有密码的账号仍能登录。原先只有密钥的账号用 `!` 标记为未设置密码，该标记无法通过 bcrypt 校验。账号名、帖子和关系都保留，没有设置通用密码。升级前先备份数据库，回退脚本无法找回摘要。
- 截至 5.2 只实现了访问令牌。当前版本已实现[刷新与撤销](sessions.md)和[浏览器自动续期](web-auth.md)。封禁阻止后续登录、刷新及业务写入，已有令牌可用于普通读取直至到期。详见[管理员权限](admin.md)。
- 同一次校验只采样一次时钟。允许签发时间 `iat` 比验证端最多快 2 秒，令牌时长必须大于 0 且不超过 15 分钟。到达 `exp` 当刻即失效，如果带有 `nbf`，未到生效时间仍拒绝。`TestIssuedAtSkew` 使用固定时钟复现边界。

## 测试和本地造数

```bash
go test ./internal/auth ./internal/users -run 'Test(AccessToken|IssuedAtSkew|InvalidClaims|LocalAuth)$'
go test -p 1 ./internal/api -run 'Test(PasswordLogin|CredentialLimit)$'
```

第一条命令不依赖数据库。第二条需要 PostgreSQL 和 Redis，会清空专用测试库。跨实例验证、过期边界和错误签名见 [JWT 测试](../internal/auth/jwt_test.go)。

压测账号从 `user1` 开始。完成[隔离造数](benchmark-environment.md)后，`make bench-tokens` 核对目标主库、环境标记、账号编号、状态和造数密码，再用压测专用 JWT 密钥签发有效期 15 分钟的令牌。文件 `.bench/load/tokens.json` 仅供压测工具和 k6 使用。`make bench-load` 每次重新签发，登录耗时不计入请求时间。请勿分享令牌或 `.bench/bench.env`。
