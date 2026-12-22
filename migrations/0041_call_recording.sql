-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Call recording (spec §6.9, "Recording"). A call names the recording in
-- progress, and keeps that it was recorded even when the file is deleted.
ALTER TABLE calls ADD COLUMN rec_id TEXT,
	ADD COLUMN rec_by TEXT REFERENCES users(id) ON DELETE SET NULL,
	ADD COLUMN rec_since TIMESTAMPTZ,
	ADD COLUMN recorded BOOLEAN NOT NULL DEFAULT FALSE;

-- Recordings whose file isn't in the chat yet: one in progress, or one a
-- stopped server left behind (the file is <data>/recordings/<id>.ogg).
CREATE TABLE call_recordings (
	id         TEXT PRIMARY KEY,
	call_id    TEXT NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
	by_user    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	by_device  TEXT NOT NULL,
	started_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- On an hcp.recording message: {"call", "seconds"}. Its file is only for
-- the people who were in that call.
ALTER TABLE messages ADD COLUMN recording JSONB;
