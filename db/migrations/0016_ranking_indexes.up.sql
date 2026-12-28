-- 为点赞榜双字段游标分页 (likes_count desc, id desc) 提供有序索引，避免同赞数漏项或重复。
create index posts_likes_count_id_idx on posts (likes_count desc, id desc);
