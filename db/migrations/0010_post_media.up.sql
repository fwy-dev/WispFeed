-- 允许纯媒体帖使用空字符串，正文仍不可为 NULL
alter table posts
    drop constraint posts_body_check,
    alter column body set default '',
    add constraint posts_body_check check (char_length(body) <= 280),
    add constraint posts_id_user_key unique (id, user_id);

create table post_media (
    id          bigint generated always as identity primary key,
    user_id     bigint      not null references users (id),
    post_id     bigint,
    media_type  text        not null check (media_type in ('image', 'video')),
    object_key  text        not null unique check (btrim(object_key) <> ''),
    cover_key   text        check (cover_key is null or (media_type = 'video' and btrim(cover_key) <> '')),
    position    integer     not null default 0 check (position >= 0),
    size_bytes  bigint      not null check (size_bytes > 0),
    status      text        not null default 'pending'
                check (status in ('pending', 'processing', 'ready', 'failed')),
    created_at  timestamptz not null default now(),

    -- 允许先上传再发帖，只有上传者可绑定附件
    foreign key (post_id, user_id) references posts (id, user_id) on delete cascade,
    check (post_id is null or status = 'ready'),
    unique (post_id, position)
);

-- 唯一索引已支持排序查询，单独索引未绑定的附件
create index post_media_unattached_idx on post_media (created_at) where post_id is null;

-- 帖子先取得 ID，再关联附件。提交时检查包括移动和移除在内的最终状态
create function check_post_content() returns trigger language plpgsql as $$
declare
    target bigint;
    needs_media boolean;
begin
    if tg_table_name = 'posts' then
        target := new.id;
    else
        target := old.post_id;
    end if;

    -- 同一帖的附件移除串行执行，级联删除时父记录已不存在
    select body !~ '[^[:space:]]' into needs_media from posts where id = target for no key update;
    if needs_media and not exists (select 1 from post_media where post_id = target) then
        raise exception 'post % requires text or media', target
            using errcode = '23514', constraint = 'posts_content_check';
    end if;
    return null;
end;
$$;

create constraint trigger posts_content
    after insert or update of body on posts
    deferrable initially deferred for each row
    when (new.body !~ '[^[:space:]]')
    execute function check_post_content();

create constraint trigger post_media_removed
    after delete or update of post_id on post_media
    deferrable initially deferred for each row
    when (old.post_id is not null)
    execute function check_post_content();
