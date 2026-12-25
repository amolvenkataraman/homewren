-- Which bridge knows which bridged person, and by what ID on its network
-- (spec §10.3). The person is shared by every bridge for the network; the ID
-- each bridge knows them by is its own, so no bridge can point another
-- owner's contact at somebody else, or learn whom another owner knows.
CREATE TABLE bridge_people (
  bridge_id TEXT NOT NULL REFERENCES bridges(id) ON DELETE CASCADE,
  user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  remote_id TEXT,
  PRIMARY KEY (bridge_id, user_id)
);
CREATE UNIQUE INDEX bridge_people_remote ON bridge_people (bridge_id, remote_id) WHERE remote_id IS NOT NULL;
CREATE INDEX bridge_people_user ON bridge_people (user_id);

-- What the built-in Matrix bridges remember, then the bridge that first wrote
-- each person down, then every bridge with them in a portal, now or before.
INSERT INTO bridge_people (bridge_id, user_id, remote_id)
SELECT b.id, u.id, g.user_id FROM bridge_matrix.ghosts g JOIN bridges b ON b.id = g.bridge_id
JOIN users u ON u.localpart = g.addr AND u.kind = 'bridged' ON CONFLICT DO NOTHING;
INSERT INTO bridge_people (bridge_id, user_id, remote_id)
SELECT bridge_id, id, remote_id FROM users WHERE kind = 'bridged' AND bridge_id IS NOT NULL ON CONFLICT DO NOTHING;
INSERT INTO bridge_people (bridge_id, user_id, remote_id)
SELECT DISTINCT c.bridge_id, u.id, u.remote_id FROM conversations c JOIN members m ON m.conv_id = c.id JOIN users u ON u.id = m.user_id
JOIN bridges b ON b.id = c.bridge_id AND b.net = split_part(u.localpart, '/', 1)
WHERE u.kind = 'bridged' ON CONFLICT DO NOTHING;

DROP INDEX users_bridged_remote;
ALTER TABLE users DROP COLUMN remote_id;
