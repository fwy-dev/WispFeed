-- 帖子评论与二级回复。根评论 root_id 为 null；回复指向所属根评论，并保留父评论与被回复用户。
create table comments (
    id               bigint generated always as identity primary key,
    post_id          bigint      not null references posts (id) on delete cascade,
    user_id          bigint      not null references users (id) on delete cascade,
    root_id          bigint      references comments (id) on delete cascade,
    parent_id        bigint      references comments (id) on delete set null,
    reply_to_user_id bigint      references users (id) on delete set null,
    body             text        not null check (char_length(btrim(body)) >= 1 and char_length(body) <= 280),
    reply_count      integer     not null default 0 check (reply_count >= 0),
    created_at       timestamptz not null default now(),
    check (
        (root_id is null and parent_id is null and reply_to_user_id is null)
        or (root_id is not null and root_id <> id)
    )
);

create index comments_post_root_id_idx on comments (post_id, id desc) where root_id is null;
create index comments_root_id_id_idx on comments (root_id, id asc) where root_id is not null;
create index comments_user_id_idx on comments (user_id);

alter table posts add column comments_count integer not null default 0 check (comments_count >= 0);

-- 扩展通知表以支持评论和回复通知，删除评论时级联清理对应通知。
alter table notifications
    drop constraint notifications_once,
    add column comment_id bigint references comments (id) on delete cascade;

create unique index notifications_like_once_idx
    on notifications (post_id, actor_id) where kind = 'like';

create unique index notifications_comment_once_idx
    on notifications (user_id, comment_id, kind) where comment_id is not null;
