-- SPDX-License-Identifier: AGPL-3.0-or-later
-- HCP reference server: initial schema (prototype)

CREATE EXTENSION IF NOT EXISTS pg_trgm;           -- substring search (Hindi, Hinglish, partial words)

-- Server-wide values. 'domain' is optional (no domain = fully local server, bare
-- usernames). It can change only while no conversation has ever had federation
-- turned on. 'media_key' signs media URLs.
CREATE TABLE server_meta (
  key    TEXT PRIMARY KEY,
  value  TEXT NOT NULL
);

-- Single-row counter for the global event seq. Taking the next value with
-- UPDATE ... RETURNING holds a row lock until commit, so events commit in seq order
-- and a client cursor can never skip past an event that commits later.
-- (A BIGSERIAL would hand out values at insert time and allow exactly that skip.)
CREATE TABLE event_seq (
  id  BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
  v   BIGINT NOT NULL
);
INSERT INTO event_seq (v) VALUES (0);

CREATE TABLE users (
  id            TEXT PRIMARY KEY,                 -- u_<uuidv7hex>
  localpart     TEXT NOT NULL UNIQUE,
  display_name  TEXT NOT NULL,
  password_hash TEXT NOT NULL,                    -- argon2id encoded string
  avatar        TEXT,                             -- sha256:<hex>
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE devices (
  id          TEXT PRIMARY KEY,                   -- d_<uuidv7hex>
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name        TEXT NOT NULL,
  token_hash  BYTEA NOT NULL UNIQUE,              -- sha256 of the bearer token
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_seen   TIMESTAMPTZ,
  revoked_at  TIMESTAMPTZ
);
CREATE INDEX devices_user ON devices(user_id);

CREATE TABLE conversations (
  id          TEXT PRIMARY KEY,                   -- c_<uuidv7hex>; globally unique, never embeds a domain
  type        TEXT NOT NULL CHECK (type IN ('direct','group')),
  title       TEXT,
  host        TEXT,                               -- hosting server's domain; NULL = this server
  -- off: local only, bare addresses, remote members impossible (default).
  -- on: open to paired servers; addresses carry the domain. One way: never back to off.
  -- locked: local only again, remote members removed, addresses keep the domain.
  federation  TEXT NOT NULL DEFAULT 'off' CHECK (federation IN ('off','on','locked')),
  -- joined: members read messages from when they joined; shared: the whole conversation.
  history     TEXT NOT NULL DEFAULT 'joined' CHECK (history IN ('joined','shared')),
  direct_key  TEXT UNIQUE,                        -- sorted "userA|userB" for direct chats
  last_n      BIGINT NOT NULL DEFAULT 0,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Global event log. seq is the sync cursor for every client.
-- seq comes from event_seq (never a sequence). For msg.* events, data holds only
-- {"id": "m_..."}; the server fills in the message's current state when serving,
-- so edited and deleted text never survives in the log.
CREATE TABLE events (
  seq         BIGINT PRIMARY KEY,
  conv_id     TEXT REFERENCES conversations(id) ON DELETE CASCADE,
  user_id     TEXT REFERENCES users(id) ON DELETE CASCADE,   -- for user-scoped events (conv_id NULL)
  type        TEXT NOT NULL,
  data        JSONB NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  CHECK (conv_id IS NOT NULL OR user_id IS NOT NULL)
);
CREATE INDEX events_conv_seq ON events(conv_id, seq);
CREATE INDEX events_user_seq ON events(user_id, seq) WHERE user_id IS NOT NULL;

CREATE TABLE members (
  conv_id     TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role        TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('owner','member')),
  read_n      BIGINT NOT NULL DEFAULT 0,
  joined_seq  BIGINT NOT NULL,                    -- seq of member.added (conv.created for founding members)
  left_seq    BIGINT,                             -- seq of member.removed; NULL while a member
  PRIMARY KEY (conv_id, user_id, joined_seq)
);
CREATE INDEX members_user ON members(user_id) WHERE left_seq IS NULL;

CREATE TABLE messages (
  id          TEXT PRIMARY KEY,                   -- m_<uuidv7hex>
  conv_id     TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  n           BIGINT NOT NULL,
  seq         BIGINT NOT NULL,                    -- seq of its msg.new event; visibility uses membership ranges on this
  sender_id   TEXT NOT NULL REFERENCES users(id),
  device_id   TEXT NOT NULL REFERENCES devices(id),
  txn         TEXT NOT NULL,
  txn_hash    BYTEA NOT NULL,                     -- sha256 of the canonical request; a retry with a different hash is conflict.txn
  type        TEXT NOT NULL,
  body        JSONB,                              -- {text, spans}; NULL when deleted
  fallback    TEXT,                               -- plain text for extension types; NULL when deleted
  files       JSONB NOT NULL DEFAULT '[]',
  reply_to    TEXT REFERENCES messages(id),
  origin      JSONB,
  edited      BOOLEAN NOT NULL DEFAULT false,
  deleted     BOOLEAN NOT NULL DEFAULT false,
  sent_at     TIMESTAMPTZ,                        -- client claim
  recv_at     TIMESTAMPTZ NOT NULL DEFAULT now(), -- authoritative
  tsv         TSVECTOR GENERATED ALWAYS AS (to_tsvector('simple', coalesce(body->>'text',''))) STORED,
  UNIQUE (conv_id, n),
  UNIQUE (device_id, txn)
);
CREATE INDEX messages_conv_seq ON messages(conv_id, seq);
CREATE INDEX messages_tsv ON messages USING GIN (tsv);
CREATE INDEX messages_trgm ON messages USING GIN ((body->>'text') gin_trgm_ops);

-- Old bodies from edits. Deleting a message deletes its revisions too (deleted means gone).
CREATE TABLE revisions (
  message_id  TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  rev         INT NOT NULL,
  body        JSONB NOT NULL,
  replaced_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (message_id, rev)
);

CREATE TABLE reactions (
  message_id  TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  key         TEXT NOT NULL CHECK (octet_length(key) BETWEEN 1 AND 64),   -- one grapheme; family emoji are 25 bytes
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (message_id, key, user_id)
);

CREATE TABLE files (
  id          TEXT PRIMARY KEY,                   -- sha256:<hex>
  mime        TEXT NOT NULL,
  size        BIGINT NOT NULL,
  width       INT,
  height      INT,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Who has uploaded each file. Content is deduplicated, so several users can own the same file.
-- Files referenced by no message_files row are garbage-collected 24 hours after upload.
CREATE TABLE uploads (
  file_id     TEXT NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (file_id, user_id)
);
CREATE INDEX uploads_user ON uploads(user_id);

CREATE TABLE message_files (
  message_id  TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  file_id     TEXT NOT NULL REFERENCES files(id),
  PRIMARY KEY (message_id, file_id)
);
CREATE INDEX message_files_file ON message_files(file_id);

-- Later: cross-protocol ID map (XMPP stanza-id, Matrix event id, provider ids)
CREATE TABLE protocol_ids (
  message_id  TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  net         TEXT NOT NULL,
  remote_id   TEXT NOT NULL,
  PRIMARY KEY (net, remote_id)
);
CREATE INDEX protocol_ids_msg ON protocol_ids(message_id);
