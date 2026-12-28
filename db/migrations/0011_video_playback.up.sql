-- 保留原片，后台处理前后的分段请求始终读取同一份内容
alter table post_media
    add column playback_key text,
    add column playback_size_bytes bigint,
    add constraint post_media_playback_check check (
        (playback_key is null and playback_size_bytes is null)
        or (media_type = 'video' and playback_key is not null and btrim(playback_key) <> ''
            and playback_key <> object_key and playback_size_bytes is not null and playback_size_bytes > 0)
    );
