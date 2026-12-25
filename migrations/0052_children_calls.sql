-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Who a child may have calls with (spec §6.13): everyone they may write to,
-- people at home and those quiet hours never stop, or nobody. Guardians and
-- the trusted adult can always call and be called.
ALTER TABLE children ADD COLUMN calls TEXT NOT NULL DEFAULT 'everyone' CHECK (calls IN ('everyone','close','off'));
