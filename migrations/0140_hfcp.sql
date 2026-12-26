-- SPDX-License-Identifier: AGPL-3.0-or-later
-- The protocol is called HFCP now, and so are its values: the network and
-- tier 'hcp' become 'hfcp', the message types hcp.* become hfcp.*. What
-- people wrote is left alone.

-- People on other servers (0006).
UPDATE users SET network = 'hfcp' WHERE network = 'hcp';

-- Messages the server wrote, and the txn that keeps a call or a recording
-- from being written down twice. A copy of another server's has its own txn.
UPDATE messages SET type = 'hfcp.' || substr(type, 5),
  txn = CASE WHEN txn LIKE 'hcp.%' THEN 'hfcp.' || substr(txn, 5) ELSE txn END
  WHERE type LIKE 'hcp.%';

-- Contact rules and allowlists (0010). A row named 'hfcp' before this meant
-- nothing, and must not start to.
DELETE FROM contact_rules WHERE network = 'hfcp';
DELETE FROM contact_allow WHERE network = 'hfcp';
UPDATE contact_rules SET network = 'hfcp' WHERE network = 'hcp';
UPDATE contact_allow SET network = 'hfcp' WHERE network = 'hcp';

-- Children's people and questions (0050, 0051).
UPDATE child_people SET network = 'hfcp' WHERE network = 'hcp';
UPDATE child_trust_asks SET network = 'hfcp' WHERE network = 'hcp';
ALTER TABLE child_people ALTER COLUMN network SET DEFAULT 'hfcp';
ALTER TABLE child_trust_asks ALTER COLUMN network SET DEFAULT 'hfcp';

-- Conversations and requests as the event log keeps them: tier, network,
-- and the lock's explanations. Inside a JSON string a quote is escaped, so
-- these patterns never match a title or a name.
UPDATE events SET data = regexp_replace(regexp_replace(data::text,
    '"(tier|network)": "hcp"', '"\1": "hfcp"', 'g'),
    '("why": "(Unverified server: a|A)n )HCP server', '\1HFCP server', 'g')::jsonb
  WHERE type IN ('conv.created', 'conv.updated', 'request.new')
    AND data::text ~ '"(tier|network)": "hcp"|"why": "(Unverified server: a|A)n HCP server';
