-- 旧表无法保存媒体，存在附件时禁止静默回退
do $$
begin
    if exists (select 1 from post_media) then
        raise exception 'archive and remove media and resolve media-only posts before rollback';
    end if;
end;
$$;

drop trigger posts_content on posts;
drop trigger post_media_removed on post_media;
drop function check_post_content();
drop table post_media;

alter table posts
    drop constraint posts_id_user_key,
    drop constraint posts_body_check,
    alter column body drop default,
    add constraint posts_body_check check (char_length(body) between 1 and 280);
