-- 为用户增加个人简介和私有 MinIO 头像对象键。
alter table users
    add column bio text not null default '' check (char_length(bio) <= 160),
    add column avatar_key text;
