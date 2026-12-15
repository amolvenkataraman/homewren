-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Calls profile (spec §6.9): calls signalled by hcpd, media through LiveKit.

CREATE TABLE calls (
  id            TEXT PRIMARY KEY,                   -- k_<uuidv7hex>; also the LiveKit room name
  conv_id       TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  kind          TEXT NOT NULL CHECK (kind IN ('audio','video')),
  caller_id     TEXT NOT NULL REFERENCES users(id),
  caller_device TEXT NOT NULL REFERENCES devices(id), -- the call log message is sent from this device
  state         TEXT NOT NULL DEFAULT 'ringing' CHECK (state IN ('ringing','active','ended')),
  started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  answered_at   TIMESTAMPTZ,                        -- first time someone other than the caller joined
  ended_at      TIMESTAMPTZ,
  end_reason    TEXT CHECK (end_reason IN ('hangup','declined','missed','failed')),
  participants  TEXT[] NOT NULL DEFAULT '{}',       -- user ids connected now (LiveKit, adjusted by join/leave hints)
  joined        TEXT[] NOT NULL DEFAULT '{}',       -- user ids ever connected or joined: the call "has had participants"
  declined      TEXT[] NOT NULL DEFAULT '{}',       -- user ids who declined
  empty_since   TIMESTAMPTZ,                        -- when LiveKit first reported the room empty after it had participants
  CHECK ((state = 'ended') = (ended_at IS NOT NULL AND end_reason IS NOT NULL))
);
-- At most one call per conversation that hasn't ended.
CREATE UNIQUE INDEX calls_one_live ON calls(conv_id) WHERE state <> 'ended';
CREATE INDEX calls_live ON calls(state) WHERE state <> 'ended';

-- The hcp.call log message carries its Call.
ALTER TABLE messages ADD COLUMN call_id TEXT REFERENCES calls(id);

-- Search finds messages by their fallback too (hcp.call log entries and extension types).
ALTER TABLE messages DROP COLUMN tsv;   -- drops messages_tsv with it
ALTER TABLE messages ADD COLUMN tsv TSVECTOR GENERATED ALWAYS AS
  (to_tsvector('simple', coalesce(body->>'text','') || ' ' || coalesce(fallback,''))) STORED;
CREATE INDEX messages_tsv ON messages USING GIN (tsv);
CREATE INDEX messages_fallback_trgm ON messages USING GIN (fallback gin_trgm_ops);
