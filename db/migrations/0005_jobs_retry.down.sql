drop index jobs_run_at_id_idx;

-- 旧版只有两种任务状态，回退前清除死信
delete from jobs where status = 'dead';

alter table jobs
    drop constraint jobs_status_check,
    add constraint jobs_status_check check (status in ('waiting', 'running')),
    drop column attempts,
    drop column run_at,
    drop column claimed_at,
    drop column last_error;
