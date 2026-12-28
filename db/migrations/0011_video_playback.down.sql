alter table post_media
    drop constraint post_media_playback_check,
    drop column playback_size_bytes,
    drop column playback_key;
