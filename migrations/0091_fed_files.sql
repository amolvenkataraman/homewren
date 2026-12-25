-- Which files each other server gave this one (GET /fed/media), so that what
-- one server may store here has a limit, and a file is asked for once from
-- each server that refers to it.
CREATE TABLE fed_files (
  peer       TEXT NOT NULL,                      -- the server's domain
  file_id    TEXT NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  fetched_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (peer, file_id)
);
CREATE INDEX fed_files_file ON fed_files(file_id);

INSERT INTO fed_files (peer, file_id)
SELECT DISTINCT c.host, mf.file_id
FROM message_files mf
JOIN messages m ON m.id = mf.message_id
JOIN conversations c ON c.id = m.conv_id
JOIN users u ON u.id = m.sender_id
WHERE c.host IS NOT NULL AND u.domain IS NOT NULL;
