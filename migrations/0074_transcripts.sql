-- SPDX-License-Identifier: AGPL-3.0-or-later
-- What was said in a voicemail, written down by this server (spec §6.9), and
-- found by searching for it. '' when there was nothing to write down.
ALTER TABLE messages ADD COLUMN transcript TEXT, ADD COLUMN transcript_lang TEXT;
CREATE INDEX messages_transcript_tsv ON messages USING GIN (to_tsvector('simple', transcript)) WHERE transcript IS NOT NULL;
CREATE INDEX messages_transcript_trgm ON messages USING GIN (transcript gin_trgm_ops) WHERE transcript IS NOT NULL;
CREATE INDEX messages_to_transcribe ON messages (id DESC) WHERE voicemail IS NOT NULL AND transcript IS NULL AND NOT deleted;

DROP TRIGGER message_words_forget ON messages;
CREATE TRIGGER message_words_forget AFTER UPDATE OF body, fallback, transcript, deleted ON messages
  FOR EACH ROW WHEN (NEW.deleted OR NEW.body IS DISTINCT FROM OLD.body OR NEW.fallback IS DISTINCT FROM OLD.fallback
    OR NEW.transcript IS DISTINCT FROM OLD.transcript)
  EXECUTE FUNCTION forget_message_words();
