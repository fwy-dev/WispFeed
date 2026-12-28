-- 消费者幂等去重表：按 (consumer, event_id) 保证 At-Least-Once 投递下的精确一次副作用。
create table mq_processed_events (
    consumer     text        not null,
    event_id     text        not null,
    processed_at timestamptz not null default now(),
    primary key (consumer, event_id)
);

-- 点赞/取消赞乱序治理状态表：按递增 seq 做条件更新，丢弃迟到的旧事件。
create table like_op_state (
    user_id    bigint      not null references users (id),
    post_id    bigint      not null references posts (id) on delete cascade,
    liked      boolean     not null,
    seq        bigint      not null,
    updated_at timestamptz not null default now(),
    primary key (user_id, post_id)
);

-- 点赞通知去重表：将“同一用户对同一帖子的点赞去重”与“未读通知聚合折叠”解耦。
create table notification_like_actors (
    post_id    bigint      not null references posts (id) on delete cascade,
    actor_id   bigint      not null references users (id),
    created_at timestamptz not null default now(),
    primary key (post_id, actor_id)
);

insert into notification_like_actors (post_id, actor_id, created_at)
select distinct post_id, actor_id, min(created_at)
from notifications
where kind = 'like' and post_id is not null
group by post_id, actor_id
on conflict do nothing;

-- 为通知表增加聚合计数与最近触发者列表（默认 1 与空数组，兼容历史数据）。
alter table notifications
    add column actor_count integer not null default 1 check (actor_count >= 1),
    add column recent_actors jsonb not null default '[]'::jsonb;

-- 加速按 (user_id, post_id) 查找未读点赞聚合通知行。
create index notifications_like_unread_lookup_idx
    on notifications (user_id, post_id, id desc)
    where kind = 'like' and read_at is null;
