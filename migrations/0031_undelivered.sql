-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Why a bridge couldn't deliver a message (spec §6.5, §10.4), so its sender
-- still sees it after the msg.status event has passed. '' is no reason given.
ALTER TABLE messages ADD COLUMN undelivered TEXT;
