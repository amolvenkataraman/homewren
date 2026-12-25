-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Pinned messages (spec §6.14): a chat's address, Wi-Fi password or
-- timetable, kept at hand. Only the message's id: what it says stays with the
-- message, and deleting that unpins it.

CREATE TABLE pins (
    message_id TEXT        PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
    conv_id    TEXT        NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    pinned_at  TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX pins_conv ON pins (conv_id, pinned_at);
