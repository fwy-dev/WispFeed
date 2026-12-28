-- 先按接口上限统计未读通知，运行 make explain Q=unread U=1
explain (analyze, costs off, timing off)
select count(*) from (
    select 1
    from notifications
    where user_id = :user and id > (select seen_notification from users where id = :user)
    limit 100
) unseen;

-- 去掉上限后统计全部未读通知
explain (analyze, costs off, timing off)
select count(*)
from notifications
where user_id = :user and id > (select seen_notification from users where id = :user);
