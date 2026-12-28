-- 大文件分片上传会话，支持按 (user_id, file_sha256) 跨实例断点续传。
create table media_uploads (
    id           uuid primary key default gen_random_uuid(),
    user_id      bigint      not null references users (id) on delete cascade,
    object_key   text        not null unique,
    s3_upload_id text        not null,
    filename     text        not null,
    content_type text        not null,
    file_size    bigint      not null check (file_size > 0),
    chunk_size   integer     not null check (chunk_size > 0),
    total_chunks integer     not null check (total_chunks > 0),
    file_sha256  text        not null check (file_sha256 ~ '^[0-9a-f]{64}$'),
    status       text        not null default 'uploading' check (status in ('uploading', 'completed', 'aborted')),
    media_id     bigint      references post_media (id) on delete set null,
    created_at   timestamptz not null default now(),
    expires_at   timestamptz not null
);

create unique index media_uploads_active_hash_idx
    on media_uploads (user_id, file_sha256) where status = 'uploading';
create index media_uploads_expires_idx on media_uploads (expires_at) where status = 'uploading';

-- 已通过 SHA-256 校验并写入 MinIO 的分片记录（1-based part_number 对应 S3 分片号）。
create table media_upload_parts (
    upload_id   uuid        not null references media_uploads (id) on delete cascade,
    part_number integer     not null check (part_number >= 1),
    size_bytes  integer     not null check (size_bytes > 0),
    sha256      text        not null check (sha256 ~ '^[0-9a-f]{64}$'),
    etag        text        not null,
    created_at  timestamptz not null default now(),
    primary key (upload_id, part_number)
);
