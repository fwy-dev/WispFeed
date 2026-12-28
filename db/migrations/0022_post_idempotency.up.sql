-- 旧客户端没有请求编号。仅对带编号的发布请求按作者去重，删帖后释放编号。
alter table posts
    add column client_request_id text
    check (client_request_id ~ '^[a-zA-Z0-9_-]{1,64}$');

create unique index posts_author_request_idx
    on posts (user_id, client_request_id)
    where client_request_id is not null;
