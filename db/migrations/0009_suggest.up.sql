-- 按粉丝数建立推荐索引，避免每次全表扫描
create index users_followers_count_idx on users (followers_count desc);
