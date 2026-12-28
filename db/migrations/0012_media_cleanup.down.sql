-- 回退前先让工作进程处理完未完成的文件回收。
do $$
begin
    if exists(select from media_staging) or exists(select from jobs where kind='media.remove') then
        raise exception 'finish media cleanup before rollback';
    end if;
end;
$$;
drop trigger media_removed on post_media;
drop function queue_media_removal();
drop table media_staging;
alter table likes drop constraint likes_post_id_fkey,
    add constraint likes_post_id_fkey foreign key (post_id) references posts(id);
alter table notifications drop constraint notifications_post_id_fkey,
    add constraint notifications_post_id_fkey foreign key (post_id) references posts(id);
