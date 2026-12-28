-- 删除旧登录凭据。无法从旧摘要推导密码，用不可登录的标记保留原账号及其内容。
alter table users
    drop constraint users_credential_check,
    drop constraint users_password_hash_check,
    drop column token_hash;

update users set password_hash = '!' where password_hash is null;

alter table users
    alter column password_hash set not null,
    add constraint users_password_hash_check check (
        password_hash = '!' or password_hash ~ '^[$]2[aby][$][0-9]{2}[$][./A-Za-z0-9]{53}$'
    );
