-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Phase 0.5: administration and push subscriptions.
-- Server settings (registration, group_limit) and the VAPID key live in server_meta.

ALTER TABLE users ADD COLUMN admin BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN disabled_at TIMESTAMPTZ;

-- An existing server's first account becomes its admin.
UPDATE users SET admin = true WHERE id = (SELECT id FROM users ORDER BY created_at, id LIMIT 1);

CREATE TABLE push_subscriptions (
  device_id   TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
  endpoint    TEXT NOT NULL,
  p256dh      BYTEA NOT NULL,                   -- the browser's P-256 public key, uncompressed (65 bytes)
  auth        BYTEA NOT NULL,                   -- the 16-byte auth secret
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_ok     TIMESTAMPTZ,
  failures    INT NOT NULL DEFAULT 0
);
