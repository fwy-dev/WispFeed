delete from notifications where comment_id is not null;

drop index notifications_comment_once_idx;
drop index notifications_like_once_idx;

alter table notifications
    drop column comment_id,
    add constraint notifications_once unique (post_id, actor_id, kind);

alter table posts drop column comments_count;

drop table comments;
