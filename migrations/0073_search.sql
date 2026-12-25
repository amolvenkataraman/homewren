-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Search that is fast for every word and finds other spellings (spec §7).

-- Newest first without looking at everything, and the usual filters.
CREATE INDEX messages_recv ON messages (recv_at DESC, id DESC);
CREATE INDEX messages_sender ON messages (sender_id);
CREATE INDEX messages_with_files ON messages (recv_at DESC, id DESC) WHERE files <> '[]';
CREATE INDEX messages_with_voicemail ON messages (recv_at DESC, id DESC) WHERE voicemail IS NOT NULL;
CREATE INDEX messages_with_links ON messages (recv_at DESC, id DESC) WHERE body->>'text' ~* 'https?://';

-- A message's words as hashes of how they sound (internal/textfold): enough
-- to find other spellings, nothing anyone can read. hcpd fills it from the
-- event log and, once, from what was there before (internal/store/search_index.go).
CREATE TABLE message_words (
  message_id  TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  recv_at     TIMESTAMPTZ NOT NULL,
  keys        INT4[] NOT NULL
);
CREATE INDEX message_words_keys ON message_words USING GIN (keys);

-- Deleted means gone, and edited words too: in the same transaction,
-- whatever code changed the message.
CREATE FUNCTION forget_message_words() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM message_words WHERE message_id = NEW.id;
  RETURN NULL;
END $$;
CREATE TRIGGER message_words_forget AFTER UPDATE OF body, fallback, deleted ON messages
  FOR EACH ROW WHEN (NEW.deleted OR NEW.body IS DISTINCT FROM OLD.body OR NEW.fallback IS DISTINCT FROM OLD.fallback)
  EXECUTE FUNCTION forget_message_words();

CREATE TABLE search_state (
  one      BOOLEAN PRIMARY KEY DEFAULT true CHECK (one),
  version  INT NOT NULL,          -- textfold.Version of message_words; another one starts it again
  upto     BIGINT NOT NULL,       -- events up to this seq are in
  back     TEXT                   -- older messages still to do have ids below this; NULL: all done
);
INSERT INTO search_state (version, upto) VALUES (0, 0);
