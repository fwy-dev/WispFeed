-- 旧结构无法表示密码账号、封禁状态和会话，禁止静默丢弃这些数据。
do $$
begin
    if exists (select from users where password_hash is not null or status <> 'active')
        or exists (select from user_sessions) then
        raise exception 'migrate password credentials, account states and sessions before rollback';
    end if;
end;
$$;

drop table user_sessions;

alter table users
    drop constraint users_credential_check,
    drop constraint users_password_hash_check,
    drop constraint users_status_check,
    drop column password_hash,
    drop column status,
    alter column token_hash set not null;
