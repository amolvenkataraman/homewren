-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Federation profile (spec §12): paired servers, remote users and replicas.

-- Remote users: people on other HCP servers who share a conversation with
-- this server's users. NULL domain = a local account. A remote user's
-- localpart column holds their qualified address (alice@a.example), which
-- can never collide with a local username because '@' isn't in the username
-- alphabet; so every existing join that renders u.localpart shows remote
-- users qualified, as §3.2 requires. Remote rows can't sign in: they have no
-- password and are created disabled.
-- network says how the remote user is reached: 'hcp' (HCP server-to-server
-- federation) or 'xmpp' (XMPP server-to-server), extensible. trust is how far
-- their server is trusted: 'paired' (admin pairing with pinned keys, the
-- closed tier) or 'open' (authenticated by its domain only, the open tier).
-- Both are NULL for local users.
ALTER TABLE users ADD COLUMN domain TEXT;
ALTER TABLE users ADD COLUMN network TEXT;
ALTER TABLE users ADD COLUMN trust TEXT CHECK (trust IN ('paired','open'));
ALTER TABLE users ADD CONSTRAINT users_remote_fields CHECK ((domain IS NULL) = (network IS NULL) AND (domain IS NULL) = (trust IS NULL));
CREATE INDEX users_domain ON users(domain) WHERE domain IS NOT NULL;

-- Servers this one federates with. The domain is identity, the URL is only
-- routing (it may be a VPN address). key is the peer's Ed25519 public key;
-- every request between the two is signed with it.
--   trust 'paired' (closed tier): an admin paired it, the key is pinned and
--     confirmed with the SAS code.
--   trust 'open' (open tier): never paired; the key comes from
--     https://<domain>/.well-known/hcp over WebPKI TLS and is cached until
--     key_expires.
CREATE TABLE fed_peers (
  domain      TEXT PRIMARY KEY,
  url         TEXT NOT NULL,                      -- the peer's API base, https://…/v1
  key         BYTEA NOT NULL,                     -- Ed25519 public key (32 bytes)
  sas         TEXT NOT NULL DEFAULT '',           -- the comparison code shown to both admins ('' for open peers)
  trust       TEXT NOT NULL DEFAULT 'paired' CHECK (trust IN ('paired','open')),
  key_expires TIMESTAMPTZ,                        -- open peers: refetch the key after this
  status      TEXT NOT NULL DEFAULT 'paired' CHECK (status IN ('paired','disabled')),
  version     TEXT,                               -- the peer's protocol version (GET /fed/info)
  features    TEXT[],                             -- what the peer carries across servers; NULL = not known yet
  via         TEXT,                               -- a third-party proxy or tunnel seen in front of the peer (warn)
  cursor      BIGINT NOT NULL DEFAULT 0,          -- the last seq of the peer's feed applied here
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_ok     TIMESTAMPTZ,                        -- last successful pull
  last_error  TEXT
);

-- One-time pairing invites made by an admin. Only a hash of the secret is kept.
CREATE TABLE fed_invites (
  secret_hash BYTEA PRIMARY KEY,
  created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at  TIMESTAMPTZ NOT NULL,
  used_at     TIMESTAMPTZ,
  used_by     TEXT                                -- the domain that paired with it
);

-- Idempotency of server-to-server writes other than sends (sends use txn):
-- the host remembers each (peer, id) and its answer for a week.
CREATE TABLE fed_writes (
  peer        TEXT NOT NULL,
  id          TEXT NOT NULL,
  status      INT NOT NULL,
  result      BYTEA NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (peer, id)
);

-- Which servers a conversation open to federation accepts members from:
-- 'paired' (default) only paired (closed-tier) HCP servers; 'any' also open-tier
-- HCP servers and XMPP contacts. Owners change it.
ALTER TABLE conversations ADD COLUMN federation_peers TEXT NOT NULL DEFAULT 'paired'
  CHECK (federation_peers IN ('paired','any'));
