create table direct_messages (
    id bigint generated always as identity primary key,
    sender_id bigint not null references users(id) on delete cascade,
    recipient_id bigint not null references users(id) on delete cascade,
    client_id text not null check (length(client_id) between 1 and 64),
    body text not null check (char_length(body) between 1 and 1000),
    created_at timestamptz not null default now(),
    read_at timestamptz,
    check (sender_id <> recipient_id),
    unique (sender_id, client_id)
);

create index direct_messages_sent on direct_messages (sender_id, recipient_id, id desc);
create index direct_messages_received on direct_messages (recipient_id, sender_id, id desc);
create index direct_messages_unread on direct_messages (recipient_id, sender_id, id) where read_at is null;
