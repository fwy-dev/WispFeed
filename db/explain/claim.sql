-- 查看任务领取开销，运行 make explain Q=claim
explain (analyze, costs off, timing off)
select id
from jobs
where status = 'waiting' and run_at <= now()
order by run_at, id
limit 1
for update skip locked;

-- 在回滚事务中临时移除索引，对比领取成本
begin;
drop index jobs_run_at_id_idx;
explain (analyze, costs off, timing off)
select id
from jobs
where status = 'waiting' and run_at <= now()
order by run_at, id
limit 1
for update skip locked;
rollback;
