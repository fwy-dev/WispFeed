-- 同分时按用户 ID 排序。保留粉丝数作为首列，关注流仍可按大号阈值查询。
create index users_suggestion_order_idx on users (followers_count desc, id asc);
drop index users_followers_count_idx;
