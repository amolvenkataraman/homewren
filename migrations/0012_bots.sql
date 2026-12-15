-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Bots profile (spec §11): bots, their commands, interactions, webhooks, and
-- what each message carries for bots.

-- A bot is a user (kind 'bot', no password) driven by a program through one
-- device, whose token starts with hcp_bot_. owner_id made it. reads is
-- 'mentions' (the default: in groups it gets only what concerns it) or 'all'.
-- reaches is the owner's statement of the hosts the program sends what it
-- reads to. A bot that reaches a refused host (§5.4) joins nothing until an
-- admin sets allow_refused. disabled_at is the admin's switch (its token
-- stops working); deleted_at removes it for good (the username stays taken,
-- because its messages keep its name).
CREATE TABLE bots (
  user_id       TEXT PRIMARY KEY REFERENCES users(id),
  owner_id      TEXT NOT NULL REFERENCES users(id),
  device_id     TEXT NOT NULL REFERENCES devices(id),
  about         TEXT,
  public        BOOLEAN NOT NULL DEFAULT false,
  reads         TEXT NOT NULL DEFAULT 'mentions' CHECK (reads IN ('mentions','all')),
  reaches       TEXT[] NOT NULL DEFAULT '{}',
  commands      JSONB NOT NULL DEFAULT '[]',
  allow_refused BOOLEAN NOT NULL DEFAULT false,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  disabled_at   TIMESTAMPTZ,
  deleted_at    TIMESTAMPTZ
);
CREATE INDEX bots_owner ON bots(owner_id) WHERE deleted_at IS NULL;

-- Messages in a group that a 'mentions' bot receives: decided when the
-- message is sent (it mentions the bot, or replies to one of its messages),
-- so later edits and deletes of it reach the bot too. User ids.
ALTER TABLE messages ADD COLUMN to_bots TEXT[] NOT NULL DEFAULT '{}';
-- Buttons on a bot's message (§11.6), and on a bot's answer the interaction
-- it answers: {id, by (localpart), command?} (§11.7). Purged with the body.
ALTER TABLE messages ADD COLUMN actions JSONB;
ALTER TABLE messages ADD COLUMN interaction JSONB;

-- A command someone invoked or a button someone pressed (§11.5, §11.6). The
-- bot answers within 15 minutes; rows are purged a day after they were made
-- (their options can hold what people typed). (device_id, txn) makes command
-- invocations idempotent.
CREATE TABLE interactions (
  id         TEXT PRIMARY KEY,                   -- i_<uuidv7hex>
  conv_id    TEXT NOT NULL REFERENCES conversations(id),
  bot_id     TEXT NOT NULL REFERENCES users(id),
  by_id      TEXT NOT NULL REFERENCES users(id),
  device_id  TEXT NOT NULL REFERENCES devices(id),
  txn        TEXT,
  txn_hash   BYTEA,
  kind       TEXT NOT NULL CHECK (kind IN ('command','action')),
  command    TEXT,
  options    JSONB,
  message_id TEXT REFERENCES messages(id),
  action     TEXT,
  answered   BOOLEAN NOT NULL DEFAULT false,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (device_id, txn)
);
CREATE INDEX interactions_created ON interactions(created_at);

-- Incoming webhooks (§11.9): a URL holding a secret posts as the bot in one
-- conversation. Only the secret's hash is stored.
CREATE TABLE bot_webhooks (
  id          TEXT PRIMARY KEY,                  -- w_<uuidv7hex>
  bot_id      TEXT NOT NULL REFERENCES users(id),
  conv_id     TEXT NOT NULL REFERENCES conversations(id),
  secret_hash BYTEA NOT NULL,
  created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX bot_webhooks_bot ON bot_webhooks(bot_id, conv_id);
