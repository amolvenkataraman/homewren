-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Voicemail for calls inside the app (spec §6.9): whether people here may
-- leave this person a message when they don't answer. Theirs to turn off.
ALTER TABLE users ADD COLUMN voicemail BOOLEAN NOT NULL DEFAULT TRUE;
