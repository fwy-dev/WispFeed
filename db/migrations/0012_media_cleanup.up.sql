-- 删除帖子时，点赞和通知随帖子一起失效。
alter table likes drop constraint likes_post_id_fkey,
    add constraint likes_post_id_fkey foreign key (post_id) references posts(id) on delete cascade;
alter table notifications drop constraint notifications_post_id_fkey,
    add constraint notifications_post_id_fkey foreign key (post_id) references posts(id) on delete cascade;

-- 先登记待写入的派生文件。进程在上传后崩溃时，清理器仍能找到对象。
create table media_staging (
    object_key text primary key,
    created_at timestamptz not null default now()
);
create index media_staging_created_idx on media_staging(created_at);

-- 级联删除和直接删除都必须在同一事务中交接文件清单。
create function queue_media_removal() returns trigger language plpgsql as $$
begin
    insert into jobs(kind,payload) values ('media.remove',
        jsonb_build_object('keys',array_remove(array[old.object_key,old.cover_key,old.playback_key],null)));
    return old;
end;
$$;
create trigger media_removed after delete on post_media
    for each row execute function queue_media_removal();
