-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Reach, contact rules and requests (spec §6.10), and network-qualified
-- addresses for people on other networks (spec §3.2).

-- How far an account's conversations may extend, set by an admin:
-- 'local' (this server), 'verified' (also paired HCP servers) or 'open'
-- (also open-tier HCP servers, XMPP and bridged networks).
ALTER TABLE users ADD COLUMN reach TEXT NOT NULL DEFAULT 'open'
  CHECK (reach IN ('local','verified','open'));

-- A local member whose membership is held:
--   request   a stranger's first contact, waiting in the person's Requests
--   declined  the person declined it: hidden for good
--   refused   out of their reach, or their rules refuse strangers: as if
--             they weren't a member at all
-- Held members get no events, pushes, unread counts or list entries, and
-- can't write. held_by is who brought them in (the request's sender).
ALTER TABLE members ADD COLUMN hold TEXT CHECK (hold IN ('request','declined','refused'));
ALTER TABLE members ADD COLUMN held_at TIMESTAMPTZ;
ALTER TABLE members ADD COLUMN held_by TEXT REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX members_held ON members(user_id) WHERE hold IS NOT NULL AND left_seq IS NULL;

-- Per person, per network (hcp, xmpp, or a bridge's net): what happens to
-- strangers. No row means the defaults: 'requests' for hcp and xmpp,
-- 'allow' for bridge networks.
CREATE TABLE contact_rules (
  user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  network   TEXT NOT NULL,
  strangers TEXT NOT NULL CHECK (strangers IN ('requests','refuse','allow')),
  contacts  BOOLEAN NOT NULL DEFAULT true,   -- people they already talk to
  paired    BOOLEAN NOT NULL DEFAULT true,   -- hcp only: people on paired servers
  PRIMARY KEY (user_id, network)
);

-- Who may always reach a person: an address (bob@example.com, or how a
-- bridged network knows them) or a whole domain (example.com), per network.
CREATE TABLE contact_allow (
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  network    TEXT NOT NULL,
  match      TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, network, match)
);

-- XMPP contacts get network-qualified keys (xmpp:bob@example.com), so the
-- same address can also be a person on an HCP server. Stored events that
-- name them follow.
UPDATE events e SET data = jsonb_set(e.data, '{addr}', to_jsonb('xmpp:' || (e.data->>'addr')))
  WHERE e.type IN ('member.added','member.removed','reaction.added','reaction.removed','read.updated')
    AND EXISTS (SELECT 1 FROM users u WHERE u.network = 'xmpp' AND u.localpart = e.data->>'addr');
UPDATE events e SET data = jsonb_set(e.data, '{by}', to_jsonb('xmpp:' || (e.data->>'by')))
  WHERE e.type IN ('member.added','member.removed')
    AND EXISTS (SELECT 1 FROM users u WHERE u.network = 'xmpp' AND u.localpart = e.data->>'by');
UPDATE users SET localpart = 'xmpp:' || localpart WHERE network = 'xmpp' AND localpart NOT LIKE 'xmpp:%';
