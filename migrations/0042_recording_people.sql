-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Who a call recording is for (spec §6.9): the users who had a confirmed
-- session in the call while it was recorded, as the media server saw it.
-- calls.joined isn't that: POST /calls/{id}/join alone adds to it.
ALTER TABLE call_recordings ADD COLUMN people TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE messages ADD COLUMN recording_people TEXT[];
