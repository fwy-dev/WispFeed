drop index if exists notifications_like_unread_lookup_idx;

alter table notifications
    drop column if exists recent_actors,
    drop column if exists actor_count;

drop table if exists notification_like_actors;
drop table if exists like_op_state;
drop table if exists mq_processed_events;
