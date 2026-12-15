-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Phase 3: XMPP client support (spec §14). XMPP is a front door onto the same
-- core: these tables only map XMPP identifiers onto HCP objects.

-- Each XMPP resource of a user is one HCP device, so XMPP sessions show (and can
-- be revoked) in "devices", and (device, txn) idempotency covers XMPP retries.
CREATE TABLE xmpp_resources (
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  resource    TEXT NOT NULL,
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, resource)
);

-- protocol_ids for XMPP: the id a client gave a message it sent (origin-id, or
-- the stanza's id attribute). Corrections, retractions, reactions, replies and
-- chat markers refer to messages by it. Our own stanza-id is the message id.
CREATE TABLE xmpp_message_ids (
  message_id  TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  conv_id     TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  xmpp_id     TEXT NOT NULL
);
CREATE INDEX xmpp_message_ids_conv ON xmpp_message_ids(conv_id, xmpp_id);

-- HTTP upload (XEP-0363) slots and download links. A slot is a random
-- capability: its PUT stores an HCP file, and its GET serves it. Files sent from
-- HCP apps get a link here too (file_id set, uploaded at creation). Rows go when
-- the file is garbage-collected.
CREATE TABLE xmpp_uploads (
  slot        TEXT PRIMARY KEY,
  user_id     TEXT REFERENCES users(id) ON DELETE CASCADE,  -- who may PUT (NULL for links to existing files)
  name        TEXT NOT NULL,
  size        BIGINT NOT NULL,
  mime        TEXT NOT NULL,
  file_id     TEXT REFERENCES files(id) ON DELETE CASCADE,   -- NULL until the PUT
  expires_at  TIMESTAMPTZ,                                   -- the PUT must arrive before this
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX xmpp_uploads_file ON xmpp_uploads(file_id);

-- Server-to-server XMPP: how far each remote XMPP contact's event feed has
-- been delivered to their server, so delivery resumes after a restart.
CREATE TABLE xmpp_remote_cursors (
  user_id     TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  seq         BIGINT NOT NULL
);

-- XEP-0357 push registrations of XMPP apps: where to send a wake-up when
-- the app's connection is gone. Only app servers that pass the third-party
-- list (spec §5.4), reached over server-to-server XMPP.
CREATE TABLE xmpp_push (
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  jid         TEXT NOT NULL,                -- the app server
  node        TEXT NOT NULL,
  options     TEXT NOT NULL DEFAULT '',     -- the publish-options form (the app's secret), as XML
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (device_id, jid, node)
);

-- XEP-0191 blocking: people and servers elsewhere a user doesn't want to
-- hear from (a bare JID, or a domain for a whole server).
CREATE TABLE xmpp_blocks (
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  jid         TEXT NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, jid)
);
