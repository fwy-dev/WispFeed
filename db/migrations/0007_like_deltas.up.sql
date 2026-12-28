-- 保存尚未计入帖子总数的点赞变化
create table like_deltas (
    id      bigint generated always as identity primary key,
    post_id bigint   not null,
    delta   smallint not null
);
