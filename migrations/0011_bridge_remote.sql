-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Bridges profile additions (spec §10.4).

-- The remote ID a household message got on a bridge's network, reported
-- with its delivery status ("sent", remote_id). Per bridge, because a
-- conversation can reach two networks. GET /bridge/messages?remote_id=
-- finds these as well as bridged messages' origin.remote_id.
CREATE TABLE message_remotes (
  message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  bridge_id  TEXT NOT NULL REFERENCES bridges(id) ON DELETE CASCADE,
  conv_id    TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  remote_id  TEXT NOT NULL,
  PRIMARY KEY (message_id, bridge_id),
  UNIQUE (bridge_id, conv_id, remote_id)
);
