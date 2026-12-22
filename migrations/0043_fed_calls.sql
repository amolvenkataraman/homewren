-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Calls between servers (spec §12.11). On a call with someone on another
-- server: the server that knows said the person called takes voicemail.
ALTER TABLE calls ADD COLUMN fed_voicemail BOOLEAN NOT NULL DEFAULT FALSE;
