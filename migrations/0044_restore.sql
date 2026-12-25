-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Restoring from a backup (spec §8, "Restoring a server").

-- Which database these rows were written in: the Postgres cluster, the
-- database and this very table. A dump carries the old value into a new
-- table, so a mismatch at start means the database was restored.
CREATE TABLE event_history (
  one      BOOLEAN PRIMARY KEY DEFAULT true CHECK (one),
  database TEXT NOT NULL DEFAULT ''   -- '' = not noted yet (just migrated)
);
INSERT INTO event_history DEFAULT VALUES;

-- One row for each restore: event numbers after after_seq and before
-- upto_seq belong to the history that was lost. The event counter jumped to
-- upto_seq, so a position in between can only come from that history.
CREATE TABLE event_gaps (
  after_seq  BIGINT PRIMARY KEY,
  upto_seq   BIGINT NOT NULL CHECK (upto_seq > after_seq),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
