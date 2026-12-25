-- Addresses (hashed) where a person was signed in, so that a stranger's wrong
-- passwords, sent from elsewhere, don't make them wait at the sign-in page.
CREATE TABLE sign_in_places (
  user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  place     BYTEA NOT NULL,
  last_used TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, place)
);
