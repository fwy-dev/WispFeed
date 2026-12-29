-- 查看关注推荐，运行 make explain Q=suggest U=42
set plan_cache_mode = force_generic_plan;
prepare suggest(bigint) as
select u.handle,
    case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
    u.followers_count as followers
from users u
where u.status = 'active' and u.id <> $1
  and not exists (
      select 1 from follows f
      where f.follower_id = $1 and f.followee_id = u.id
  )
order by u.followers_count desc, u.id asc
limit 3;
explain (analyze, costs off, timing off) execute suggest(:user);
