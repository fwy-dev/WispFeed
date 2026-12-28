delete from notifications where post_id is null or kind in ('follow', 'mention');

drop index notifications_mention_once_idx;
drop index notifications_follow_once_idx;
drop index notifications_user_unread_idx;

alter table notifications
    drop column read_at,
    alter column post_id set not null;
