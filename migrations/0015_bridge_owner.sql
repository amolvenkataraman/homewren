-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Bridges have one owner (spec §10, §10.9; owner's decision 2026-12-15).
--
-- Before: an admin registered a bridge with an address range (prefix "mx.",
-- "dc."), and people allowed it to act for them (bridge_grants). Now every
-- bridge belongs to one person, who set it up for themselves; it acts only
-- as them and as its network's bridged people, and only in their portals.
--
-- Addresses: a bridged person is "<net>/<id>" and a bridge's own user is
-- "*<net>/<owner>". Usernames never contain "/" or "*", so neither can
-- collide with a person.

ALTER TABLE bridges ADD COLUMN owner_id TEXT REFERENCES users(id);
-- An admin approved the refused hosts the bridge reaches (§10.1).
ALTER TABLE bridges ADD COLUMN allow_refused BOOLEAN NOT NULL DEFAULT false;
-- The bridge relays household members other than its owner, labelled (§10.6).
ALTER TABLE bridges ADD COLUMN relays_household BOOLEAN NOT NULL DEFAULT false;
-- Why an admin must act on this bridge (the migration's notes).
ALTER TABLE bridges ADD COLUMN note TEXT;
-- Prefixes are history: new bridges have none.
ALTER TABLE bridges ALTER COLUMN prefix DROP NOT NULL;

-- An admin registered every existing bridge: that was the approval.
UPDATE bridges SET allow_refused = true;

-- Owner: the one person who allowed the bridge.
WITH g AS (
  SELECT gr.bridge_id, min(gr.user_id) AS uid, count(*) AS n
  FROM bridge_grants gr JOIN users u ON u.id = gr.user_id
  WHERE u.kind = 'person' AND u.domain IS NULL
  GROUP BY gr.bridge_id)
UPDATE bridges b SET owner_id = g.uid FROM g
WHERE g.bridge_id = b.id AND g.n = 1 AND b.deleted_at IS NULL;

-- One bridge per person and network: the oldest keeps its owner.
WITH r AS (
  SELECT id, row_number() OVER (PARTITION BY owner_id, net ORDER BY created_at, id) AS rn
  FROM bridges WHERE owner_id IS NOT NULL AND deleted_at IS NULL)
UPDATE bridges b SET owner_id = NULL,
  note = 'Its only user already has a bridge for this network. An admin must name another owner (PATCH /admin/bridges/{id} {owner, disabled: false}) or delete it.'
FROM r WHERE r.id = b.id AND r.rn > 1;

-- Without an owner, a bridge is paused until an admin names one.
UPDATE bridges SET disabled_at = COALESCE(disabled_at, now()),
  note = COALESCE(note, 'No single person allowed this bridge, so it has no owner. An admin must name one (PATCH /admin/bridges/{id} {owner, disabled: false}) or delete it.')
WHERE owner_id IS NULL AND deleted_at IS NULL;
UPDATE users SET disabled_at = COALESCE(disabled_at, now())
WHERE id IN (SELECT user_id FROM bridges WHERE owner_id IS NULL);

CREATE UNIQUE INDEX bridges_owner_net ON bridges(owner_id, net) WHERE owner_id IS NOT NULL AND deleted_at IS NULL;

-- A bridge's own user: *<net>/<owner>, or *<net>/!<bridge id> without one.
UPDATE users u SET localpart = '*' || b.net || '/' || COALESCE(o.localpart, '!' || b.id)
FROM bridges b LEFT JOIN users o ON o.id = b.owner_id
WHERE b.user_id = u.id;

-- Bridged people: <net>/<id>, the id from their remote_id (no leading @,
-- lowercase, no whitespace, at most 200 characters), else what followed
-- the prefix. A second person with the same address keeps ~2, ~3 ….
DROP INDEX users_bridge_remote;
WITH m AS (
  SELECT u.id, b.net || '/' || left(lower(regexp_replace(regexp_replace(
           COALESCE(NULLIF(u.remote_id, ''), substr(u.localpart, length(coalesce(b.prefix, '')) + 1)),
           '^@', ''), '[\s@]', '_', 'g')), 195) AS addr
  FROM users u JOIN bridges b ON b.id = u.bridge_id
  WHERE u.kind = 'bridged'),
r AS (SELECT id, addr, row_number() OVER (PARTITION BY addr ORDER BY id) AS rn FROM m)
UPDATE users u SET localpart = CASE WHEN r.rn = 1 THEN r.addr ELSE r.addr || '~' || r.rn END,
  remote_id = CASE WHEN r.rn = 1 THEN u.remote_id ELSE NULL END
FROM r WHERE r.id = u.id;

-- One remote person, one user, per network: remote_id is unique per net
-- (the part of the address before the first "/").
CREATE UNIQUE INDEX users_bridged_remote ON users (split_part(localpart, '/', 1), remote_id)
  WHERE kind = 'bridged' AND remote_id IS NOT NULL;

-- Consent is implicit for the owner: grants are gone.
DROP TABLE bridge_grants;
