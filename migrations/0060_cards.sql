-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Cards (spec §6.5): messages with parts people change together, such as a
-- poll's votes or a list's items. The state is one JSON value on the message,
-- always changed under the message's row lock, so changes made at the same
-- time follow each other and none is lost. NULL on every other message, and
-- when deleted: the content lives nowhere else.
ALTER TABLE messages ADD COLUMN card JSONB;
