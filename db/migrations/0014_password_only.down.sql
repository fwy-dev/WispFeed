-- 已删除的密钥摘要不可恢复。存在未设密码的账号时，旧约束无法满足。
do $$
begin
    if exists (select from users where password_hash = '!') then
        raise exception 'set passwords for locked accounts before rollback';
    end if;
end;
$$;

alter table users
    drop constraint users_password_hash_check,
    alter column password_hash drop not null,
    add column token_hash bytea unique,
    add constraint users_password_hash_check check (
        password_hash is null or password_hash ~ '^[$]2[aby][$][0-9]{2}[$][./A-Za-z0-9]{53}$'
    ),
    add constraint users_credential_check check (token_hash is not null or password_hash is not null);
