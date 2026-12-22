-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Status sharing (spec §6.12): whether a person's status also goes to
-- people they talk to on other servers and networks, over connections whose
-- lock is yellow or better. Theirs to turn off; the status itself is still
-- never stored.
ALTER TABLE users ADD COLUMN share_status BOOLEAN NOT NULL DEFAULT TRUE;
