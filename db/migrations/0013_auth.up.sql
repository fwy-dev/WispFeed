-- 旧账号继续使用原令牌，新账号可以只设置密码。两种摘要不能相互转换。
alter table users
    alter column token_hash drop not null,
    add column password_hash text,
    add column status text not null default 'active',
    add constraint users_status_check check (status in ('active', 'banned')),
    add constraint users_credential_check check (token_hash is not null or password_hash is not null),
    add constraint users_password_hash_check check (
        password_hash is null or password_hash ~ '^[$]2[aby][$][0-9]{2}[$][./A-Za-z0-9]{53}$'
    );

-- 一次登录对应一条会话。刷新令牌使用安全随机数，数据库只保存其 SHA-256 摘要。
create table user_sessions (
    id                 uuid primary key default gen_random_uuid(),
    user_id            bigint not null references users(id) on delete cascade,
    refresh_token_hash bytea not null unique check (octet_length(refresh_token_hash) = 32),
    created_at         timestamptz not null default now(),
    expires_at         timestamptz not null,
    revoked_at         timestamptz,
    check (expires_at > created_at),
    check (revoked_at is null or revoked_at >= created_at)
);

create index user_sessions_user_id_idx on user_sessions(user_id);
create index user_sessions_expires_at_idx on user_sessions(expires_at);
