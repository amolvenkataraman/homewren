-- SPDX-License-Identifier: AGPL-3.0-or-later
-- What an account may do, set by an admin (spec §6.15), for a server that
-- also has friends on it: how far it reaches, its calls, attachments, own
-- bots and bridges, and how much it may send to people elsewhere.

-- 'servers': other HCP servers and XMPP, but no bridged networks.
ALTER TABLE users DROP CONSTRAINT users_reach_check;
ALTER TABLE users ADD CONSTRAINT users_reach_check CHECK (reach IN ('local','verified','servers','open'));

-- {calls, files: "home" | "off", links: "off", new_per_day, per_hour}; what
-- is missing isn't limited.
ALTER TABLE users ADD COLUMN limits JSONB NOT NULL DEFAULT '{}';

-- Whom an account with a new_per_day limit wrote to first, outside this
-- server. Each counts on its day, and is known from then on.
CREATE TABLE outside_firsts (
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  addr    TEXT NOT NULL,
  at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, addr)
);

-- Who a child may exchange attachments with (spec §6.13), as for calls.
ALTER TABLE children ADD COLUMN files TEXT NOT NULL DEFAULT 'everyone' CHECK (files IN ('everyone','close','off'));
