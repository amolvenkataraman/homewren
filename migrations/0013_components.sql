-- SPDX-License-Identifier: AGPL-3.0-or-later
-- XMPP components (XEP-0114) are bridges (spec §14.13, §10.1 transport).

-- A bridge registered with "transport": "xmpp-component" connects to the
-- component port instead of using a bridge token. domain is its component
-- domain (telegram.home.example); every JID on it is one of the bridge's
-- users or rooms. The secret it proves in the handshake is never stored:
-- it is derived from a server key kept on disk (not in the database) and
-- nonce, and secret_hash (SHA-256 of the secret) checks the derivation.
-- cursor is the last event seq relayed to the component.
CREATE TABLE bridge_components (
  bridge_id   TEXT PRIMARY KEY REFERENCES bridges(id) ON DELETE CASCADE,
  domain      TEXT NOT NULL UNIQUE,
  nonce       BYTEA NOT NULL,
  secret_hash BYTEA NOT NULL,
  cursor      BIGINT NOT NULL DEFAULT 0,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
