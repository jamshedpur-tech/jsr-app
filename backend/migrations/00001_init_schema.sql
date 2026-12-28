-- +goose Up
CREATE TABLE users (
    id              BIGINT PRIMARY KEY,
    handle          TEXT UNIQUE NOT NULL CHECK (handle ~ '^[a-z0-9_]{3,24}$'),
    display_name    TEXT NOT NULL CHECK (char_length(display_name) BETWEEN 1 AND 40),
    avatar_key      TEXT,
    email           TEXT UNIQUE NOT NULL,
    verified_badge  SMALLINT NOT NULL DEFAULT 0, -- bitmask: 1=local, 2=college, 4=dev
    is_shadowbanned BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE auth_identities (
    provider        SMALLINT NOT NULL, -- 1=google, 2=email_otp, 3=passkey
    provider_sub    TEXT NOT NULL,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (provider, provider_sub)
);

CREATE TABLE refresh_tokens (
    token_hash      BYTEA PRIMARY KEY, -- SHA-256 of opaque 32-byte token
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id       TEXT NOT NULL,
    family_id       BIGINT NOT NULL,   -- Reuse detection revokes entire family
    expires_at      TIMESTAMPTZ NOT NULL,
    revoked_at      TIMESTAMPTZ
);
CREATE INDEX idx_refresh_user ON refresh_tokens(user_id) WHERE revoked_at IS NULL;

CREATE TABLE communities (
    id              BIGINT PRIMARY KEY,
    slug            TEXT UNIQUE NOT NULL,
    name            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    category        TEXT NOT NULL DEFAULT '',
    icon_key        TEXT,
    owner_id        BIGINT NOT NULL REFERENCES users(id),
    invite_code     TEXT UNIQUE NOT NULL,
    is_public       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE channels (
    id              BIGINT PRIMARY KEY,
    community_id    BIGINT NOT NULL REFERENCES communities(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    topic           TEXT NOT NULL DEFAULT '',
    kind            SMALLINT NOT NULL DEFAULT 0, -- 0=text, 1=announcement, 2=voice(P2)
    slowmode_sec    SMALLINT NOT NULL DEFAULT 0,
    position        SMALLINT NOT NULL DEFAULT 0,
    last_message_id BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX idx_channels_comm ON channels(community_id, position);

CREATE TABLE memberships (
    community_id    BIGINT NOT NULL REFERENCES communities(id) ON DELETE CASCADE,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_bits       BIGINT NOT NULL DEFAULT 1, -- RBAC bitmask
    muted_until     TIMESTAMPTZ,
    joined_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (community_id, user_id)
);

CREATE TABLE messages (
    id              BIGINT NOT NULL,
    channel_id      BIGINT NOT NULL,
    author_id       BIGINT NOT NULL,
    client_nonce    UUID NOT NULL,
    body            TEXT NOT NULL CHECK (char_length(body) <= 4000),
    reply_to_id     BIGINT,
    attachments     JSONB,
    mentions        BIGINT[],
    edited_at       TIMESTAMPTZ,
    deleted_at      TIMESTAMPTZ,
    PRIMARY KEY (channel_id, id)
) PARTITION BY RANGE (id);

CREATE UNIQUE INDEX idx_messages_idempotency ON messages(channel_id, author_id, client_nonce, id);

CREATE TABLE read_states (
    user_id         BIGINT NOT NULL,
    channel_id      BIGINT NOT NULL,
    last_read_id    BIGINT NOT NULL DEFAULT 0,
    mention_count   INT NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, channel_id)
);

CREATE TABLE device_tokens (
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id       TEXT NOT NULL,
    platform        SMALLINT NOT NULL, -- 1=android_fcm, 2=ios_apns
    push_token      TEXT NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, device_id)
);

CREATE TABLE reports (
    id              BIGINT PRIMARY KEY,
    reporter_id     BIGINT NOT NULL,
    target_user_id  BIGINT,
    channel_id      BIGINT,
    message_id      BIGINT,
    reason          SMALLINT NOT NULL,
    notes           TEXT,
    status          SMALLINT NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE event_outbox (
    id              BIGINT PRIMARY KEY,
    subject         TEXT NOT NULL,
    payload         BYTEA NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at    TIMESTAMPTZ
);
CREATE INDEX idx_outbox_pending ON event_outbox(id) WHERE published_at IS NULL;

CREATE TABLE message_reactions (
    channel_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    user_id    BIGINT NOT NULL,
    emoji      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel_id, message_id, user_id, emoji)
);

CREATE TABLE email_otps (
    email      TEXT PRIMARY KEY,
    code_hash  BYTEA NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    attempts   SMALLINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE media_objects (
    object_key   TEXT PRIMARY KEY,
    uploader_id  BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    content_type TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL,
    verified     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE media_objects, email_otps, message_reactions, event_outbox, reports,
           device_tokens, read_states, messages, memberships, channels,
           communities, refresh_tokens, auth_identities, users;
