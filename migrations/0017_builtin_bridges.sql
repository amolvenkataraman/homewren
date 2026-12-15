-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Built-in bridges (spec §10.10; owner's decision 2026-12-15): bridge code
-- compiled into hcpd and run by a supervised worker process that hcpd
-- starts from its own binary. Matrix is the first.
--
-- This file: what hcpd itself keeps (the admin's switch per network, the
-- chosen people, and each built-in bridge's account and sealed secrets).
-- 0018 holds the Matrix worker's own schema.

-- The admin's switch per built-in network: off (the default), everyone, or
-- chosen people only.
-- Catch-up (spec §10.1): after an outage the bridge fetches missed upstream
-- messages no older than catchup_max_age seconds (default 72 hours) and at
-- most catchup_max_events per room, and says so when it stops early.
CREATE TABLE builtin_networks (
  net                TEXT PRIMARY KEY,
  mode               TEXT NOT NULL DEFAULT 'off' CHECK (mode IN ('off', 'everyone', 'chosen')),
  catchup_max_age    INTEGER NOT NULL DEFAULT 259200 CHECK (catchup_max_age BETWEEN 0 AND 2592000),
  catchup_max_events INTEGER NOT NULL DEFAULT 1000 CHECK (catchup_max_events BETWEEN 0 AND 10000),
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- People an admin turned a network on for (mode 'chosen').
CREATE TABLE builtin_network_people (
  net     TEXT NOT NULL,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY (net, user_id)
);

-- A built-in bridge: its module, the remote account it runs, and its
-- secrets (access token, pickle key), each sealed with bridges.key in the
-- data directory and bound to the bridge id and field name. A bridge
-- without a row here is an external one.
CREATE TABLE bridge_builtin (
  bridge_id  TEXT PRIMARY KEY REFERENCES bridges(id) ON DELETE CASCADE,
  module     TEXT NOT NULL,
  account    TEXT,                    -- the remote account, such as @alice:example.org
  server     TEXT,                    -- its client API, such as https://matrix.example.org
  device     TEXT,                    -- the device the bridge logged in as
  secrets    JSONB NOT NULL DEFAULT '{}',
  verified   BOOLEAN NOT NULL DEFAULT false, -- the device was cross-signed at login
  note       TEXT,                    -- the worker's last problem with the account
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
