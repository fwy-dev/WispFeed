-- 向帖子作者记录互动通知
create table notifications (
    id         bigint generated always as identity primary key,
    user_id    bigint      not null references users (id),
    kind       text        not null,
    actor_id   bigint      not null references users (id),
    post_id    bigint      not null references posts (id),
    created_at timestamptz not null default now(),
    constraint notifications_once unique (post_id, actor_id, kind)
);

create index notifications_user_id_id_idx on notifications (user_id, id desc);

-- 该用户已读至此通知 ID
alter table users add column seen_notification bigint not null default 0;
