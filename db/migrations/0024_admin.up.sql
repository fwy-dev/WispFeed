-- 仅通过受信任的数据库运维操作授予权限，现有账号和新注册账号均为普通用户。
alter table users add column is_admin boolean not null default false;
