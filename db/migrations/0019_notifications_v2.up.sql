-- 支持逐条已读（read_at）与不依赖帖子的关注通知（post_id 可空）。
alter table notifications
    alter column post_id drop not null,
    add column read_at timestamptz;

-- 将此前已通过 seen_notification 连续标记已读的通知回填 read_at。
update notifications n
set read_at = n.created_at
from users u
where u.id = n.user_id and n.id <= u.seen_notification;

-- 为未读计数 99+ 封顶查询提供局部索引。
create index notifications_user_unread_idx
    on notifications (user_id, id desc) where read_at is null;

-- 关注通知按 (user_id, actor_id) 去重，评论 @提及按 (user_id, comment_id) 去重。
create unique index notifications_follow_once_idx
    on notifications (user_id, actor_id) where kind = 'follow';

create unique index notifications_mention_once_idx
    on notifications (user_id, comment_id) where kind = 'mention' and comment_id is not null;
