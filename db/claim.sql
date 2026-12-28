-- 领取最早到期的等待任务，运行 make claim 查看
select id, kind
from jobs
where status = 'waiting'
order by id
limit 1
for update skip locked;
