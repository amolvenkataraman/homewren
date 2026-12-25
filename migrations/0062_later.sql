-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Messages written now and sent later (spec §7.1), private to their author.
-- content and txn_hash go as soon as a message was sent or cancelled: from
-- then on the row only keeps a retry of its request from making another.

CREATE TABLE later (
    id         TEXT        PRIMARY KEY,                    -- l_<uuidv7hex>
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id  TEXT        NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    conv_id    TEXT        NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    txn        TEXT        NOT NULL,
    txn_hash   BYTEA,
    content    JSONB,                                      -- {type, body, reply_to, files}
    files      TEXT[]      NOT NULL DEFAULT '{}',          -- kept from the media gc
    at         TIMESTAMPTZ NOT NULL,                       -- when it is meant to go
    next_try   TIMESTAMPTZ NOT NULL,
    tries      INT         NOT NULL DEFAULT 0,
    state      TEXT        NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'sending', 'failed', 'sent', 'cancelled')),
    error      TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    done_at    TIMESTAMPTZ,
    UNIQUE (device_id, txn)
);
CREATE INDEX later_due ON later (next_try) WHERE state = 'waiting';
CREATE INDEX later_user ON later (user_id) WHERE state IN ('waiting', 'sending', 'failed');
