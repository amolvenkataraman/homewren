-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Presence (spec §6.12): the status a person sets, kept across restarts and
-- devices. "Automatic" (online or idle from activity) is the absence of a
-- row. Live presence itself (who is connected, active or idle) is never
-- stored: it lives in memory and goes out as ephemeral events only.
CREATE TABLE user_status (
  user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  status     TEXT NOT NULL CHECK (status IN ('idle','dnd','invisible')),
  until      TIMESTAMPTZ,                       -- NULL: until the person changes it
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- What kind of device this is, declared at login: a phone counts as
-- "mobile" in presence (online on a phone).
ALTER TABLE devices ADD COLUMN platform TEXT CHECK (platform IN ('mobile','desktop','web'));
