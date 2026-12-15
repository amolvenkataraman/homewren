-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Bridges profile (spec §10): bridges, their users, portals and grants.

-- What kind of account a user row is: a person (default), a bot (§11; for now
-- only a bridge's own user) or a bridged person on another network (§10.3).
ALTER TABLE users ADD COLUMN kind TEXT NOT NULL DEFAULT 'person' CHECK (kind IN ('person','bot','bridged'));

-- A bridge owns an address range (prefix) and acts for it. user_id is its own
-- user (<prefix>bridge, kind bot) and device_id the one device its token
-- signs in as. reaches is the admin's statement of the hosts the bridge
-- process connects to; features what it carries (NULL = the default set).
-- disabled_at pauses it (its token stops working); deleted_at removes it for
-- good: its users are disabled and leave every conversation, and its prefix
-- stays reserved because those usernames still exist.
CREATE TABLE bridges (
  id          TEXT PRIMARY KEY,                       -- b_<uuidv7hex>
  net         TEXT NOT NULL,
  prefix      TEXT NOT NULL UNIQUE,                   -- "wa.", "dc."
  name        TEXT NOT NULL,
  about       TEXT,
  federated   BOOLEAN NOT NULL,
  reaches     TEXT[] NOT NULL DEFAULT '{}',
  features    TEXT[],
  user_id     TEXT NOT NULL REFERENCES users(id),
  device_id   TEXT NOT NULL REFERENCES devices(id),
  created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  disabled_at TIMESTAMPTZ,
  deleted_at  TIMESTAMPTZ
);

-- The bridge a user belongs to: its own user and every bridged user in its
-- range. remote_id is the stable ID on the other network (unique per
-- bridge), remote how people recognise them there.
ALTER TABLE users ADD COLUMN bridge_id TEXT REFERENCES bridges(id);
ALTER TABLE users ADD COLUMN remote_id TEXT;
ALTER TABLE users ADD COLUMN remote TEXT;
CREATE UNIQUE INDEX users_bridge_remote ON users(bridge_id, remote_id) WHERE remote_id IS NOT NULL;
CREATE INDEX users_bridge ON users(bridge_id) WHERE bridge_id IS NOT NULL;

-- Portals: conversations that mirror one remote chat (§10.4). remote_id is
-- unique per bridge; bridge_servers are the remote servers a federated
-- network reports for it.
ALTER TABLE conversations ADD COLUMN bridge_id TEXT REFERENCES bridges(id);
ALTER TABLE conversations ADD COLUMN remote_id TEXT;
ALTER TABLE conversations ADD COLUMN bridge_servers TEXT[] NOT NULL DEFAULT '{}';
CREATE UNIQUE INDEX conversations_portal ON conversations(bridge_id, remote_id) WHERE bridge_id IS NOT NULL;

-- A message's remote ID (origin.remote_id) is unique per conversation, so a
-- bridge finds the HCP message for a remote one (§10.4).
CREATE UNIQUE INDEX messages_origin_remote ON messages(conv_id, (origin->>'remote_id')) WHERE origin->>'remote_id' IS NOT NULL;

-- People who allowed a bridge to act as them (§10.5).
CREATE TABLE bridge_grants (
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bridge_id   TEXT NOT NULL REFERENCES bridges(id) ON DELETE CASCADE,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, bridge_id)
);
