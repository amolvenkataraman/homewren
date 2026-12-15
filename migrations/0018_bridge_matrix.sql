-- SPDX-License-Identifier: AGPL-3.0-or-later
-- The built-in Matrix bridge's own state (spec §10.10), in schema
-- bridge_matrix, keyed by HCP bridge id. Only the bridge worker reads and
-- writes it, connecting as a role that owns this schema and nothing else
-- where the database allows (internal/bridgehost/db.go). mautrix-go's
-- crypto and room-state stores (crypto_*, mx_*) live here too and create
-- and upgrade their own tables: the one exception to "numbered SQL only"
-- (docs/09-DECISIONS.md). `hcpd bridge matrix` (external mode) applies
-- this file to its own database.

-- The Matrix worker's own state, keyed by bridge id.
CREATE SCHEMA IF NOT EXISTS bridge_matrix;

CREATE TABLE bridge_matrix.bridges (
  bridge_id     TEXT PRIMARY KEY,
  cursor        BIGINT NOT NULL DEFAULT 0,    -- hcpd's feed position
  started       BOOLEAN NOT NULL DEFAULT false,
  bridge_device TEXT NOT NULL DEFAULT '',     -- the bridge's own device on hcpd
  owner_dm      TEXT NOT NULL DEFAULT ''      -- its direct conversation with its owner
);

CREATE TABLE bridge_matrix.accounts (
  bridge_id  TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL,
  device_id  TEXT NOT NULL,
  homeserver TEXT NOT NULL,
  next_batch TEXT NOT NULL DEFAULT '',
  problem    TEXT,
  created    BIGINT NOT NULL DEFAULT 0,
  synced_at  BIGINT NOT NULL DEFAULT 0   -- Unix ms of the last /sync handled (catch-up notices)
);

CREATE TABLE bridge_matrix.portals (
  bridge_id          TEXT NOT NULL,
  room_id            TEXT NOT NULL,
  conv_id            TEXT NOT NULL,
  direct             BOOLEAN NOT NULL DEFAULT false,
  encrypted          BOOLEAN NOT NULL DEFAULT false,
  title              TEXT NOT NULL DEFAULT '',
  servers            JSONB NOT NULL DEFAULT '[]',
  reported_encrypted BOOLEAN,
  members            JSONB NOT NULL DEFAULT '[]',
  created            BIGINT NOT NULL DEFAULT 0,
  request            TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (bridge_id, room_id)
);
CREATE INDEX portals_conv ON bridge_matrix.portals (bridge_id, conv_id);

-- An HCP message and the Matrix event(s) that carry it.
CREATE TABLE bridge_matrix.links (
  bridge_id TEXT NOT NULL,
  event_id  TEXT NOT NULL,
  room_id   TEXT NOT NULL,
  conv_id   TEXT NOT NULL,
  msg_id    TEXT NOT NULL,
  n         BIGINT NOT NULL DEFAULT 0,
  sender    TEXT NOT NULL DEFAULT '',
  label     TEXT NOT NULL DEFAULT '',
  extra     JSONB NOT NULL DEFAULT '[]',
  edits     JSONB NOT NULL DEFAULT '[]',
  from_hcp  BOOLEAN NOT NULL DEFAULT false,
  at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (bridge_id, event_id)
);
CREATE INDEX links_msg ON bridge_matrix.links (bridge_id, msg_id);
CREATE INDEX links_conv_n ON bridge_matrix.links (bridge_id, conv_id, n);
CREATE INDEX links_at ON bridge_matrix.links (bridge_id, at);

-- Edits and further file events of a linked message.
CREATE TABLE bridge_matrix.link_events (
  bridge_id     TEXT NOT NULL,
  event_id      TEXT NOT NULL,
  main_event_id TEXT NOT NULL,
  PRIMARY KEY (bridge_id, event_id)
);

CREATE TABLE bridge_matrix.reactions (
  bridge_id TEXT NOT NULL,
  event_id  TEXT NOT NULL,
  room_id   TEXT NOT NULL,
  msg_id    TEXT NOT NULL,
  key       TEXT NOT NULL,
  addr      TEXT NOT NULL,
  sender    TEXT NOT NULL,
  at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (bridge_id, event_id)
);
CREATE INDEX reactions_msg ON bridge_matrix.reactions (bridge_id, msg_id, key, addr);

-- Bridged users the bridge provisioned (remote Matrix people).
CREATE TABLE bridge_matrix.ghosts (
  bridge_id    TEXT NOT NULL,
  user_id      TEXT NOT NULL,
  addr         TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (bridge_id, user_id)
);
CREATE INDEX ghosts_addr ON bridge_matrix.ghosts (bridge_id, addr);

-- Things done once: Matrix events handled, owner commands answered,
-- invitations refused, changes made in hcpd whose echo to skip.
CREATE TABLE bridge_matrix.marks (
  bridge_id TEXT NOT NULL,
  kind      TEXT NOT NULL,
  key       TEXT NOT NULL,
  at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (bridge_id, kind, key)
);
CREATE INDEX marks_at ON bridge_matrix.marks (bridge_id, at);
