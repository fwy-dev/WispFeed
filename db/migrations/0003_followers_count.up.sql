alter table users add column followers_count integer not null default 0;

-- 根据已有关注关系回填粉丝数
update users u
set followers_count = c.n
from (select followee_id, count(*) as n from follows group by followee_id) c
where u.id = c.followee_id;
