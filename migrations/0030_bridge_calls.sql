-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Calls through a bridge (spec §10.11): lines, the people allowed on them,
-- the far side of a call, and transfers.

-- An admin approved the bridge for calls; the lines it declared ([{id, label}]).
ALTER TABLE bridges ADD COLUMN allow_calls BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE bridges ADD COLUMN lines JSONB NOT NULL DEFAULT '[]';

-- People other than the bridge's owner who may call from a line (calls only).
CREATE TABLE bridge_line_people (
  bridge_id       TEXT NOT NULL REFERENCES bridges(id) ON DELETE CASCADE,
  line            TEXT NOT NULL,
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  minutes_per_day INTEGER CHECK (minutes_per_day BETWEEN 1 AND 1440),
  granted_by      TEXT NOT NULL REFERENCES users(id),
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (bridge_id, line, user_id)
);

-- A calls-only chat: a person allowed on one of bridge_id's lines and a
-- bridged person. The bridge's owner isn't in it, so none of the bridge's
-- portal rules (which all go through its owner's membership) reach it.
ALTER TABLE conversations ADD COLUMN shared_to TEXT REFERENCES users(id);

ALTER TABLE calls ADD COLUMN bridge_id      TEXT REFERENCES bridges(id); -- the bridge that carries this call, if any
ALTER TABLE calls ADD COLUMN line           TEXT;                        -- the bridge's line id
ALTER TABLE calls ADD COLUMN line_label     TEXT;                        -- its label then
ALTER TABLE calls ADD COLUMN person         TEXT REFERENCES users(id);   -- the household member in it
ALTER TABLE calls ADD COLUMN remote_user    TEXT REFERENCES users(id);   -- the bridged person in it
ALTER TABLE calls ADD COLUMN remote_state   TEXT;
ALTER TABLE calls ADD COLUMN remote_reason  TEXT;
ALTER TABLE calls ADD COLUMN remote_left    BOOLEAN NOT NULL DEFAULT false; -- the far side (or the bridge) ended it
ALTER TABLE calls ADD COLUMN person_seen    BOOLEAN NOT NULL DEFAULT false; -- the person's media connected at least once
ALTER TABLE calls ADD COLUMN xfer_to        TEXT REFERENCES users(id);   -- handed to
ALTER TABLE calls ADD COLUMN xfer_call      TEXT REFERENCES calls(id);   -- as this call
ALTER TABLE calls ADD COLUMN xfer_mode      TEXT;
ALTER TABLE calls ADD COLUMN xfer_state     TEXT;
ALTER TABLE calls ADD COLUMN from_by        TEXT REFERENCES users(id);   -- handed over by
ALTER TABLE calls ADD COLUMN from_call      TEXT REFERENCES calls(id);   -- out of this call
ALTER TABLE calls ADD COLUMN from_mode      TEXT;
ALTER TABLE calls ADD COLUMN from_state     TEXT;
ALTER TABLE calls ADD COLUMN from_returned  BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE calls ADD COLUMN cost           NUMERIC(12,4);
ALTER TABLE calls ADD COLUMN currency       TEXT;
CREATE INDEX calls_usage ON calls (bridge_id, started_at) WHERE bridge_id IS NOT NULL;

-- A voicemail (spec §6.5): an audio message left when a call went unanswered.
ALTER TABLE messages ADD COLUMN voicemail JSONB;
