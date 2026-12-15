-- The migration of the example: idempotent, so that every deploy can run it.
CREATE TABLE IF NOT EXISTS greeting (
  id integer PRIMARY KEY,
  text text NOT NULL
);

INSERT INTO greeting (id, text) VALUES (1, 'stored in the database')
ON CONFLICT (id) DO UPDATE SET text = EXCLUDED.text;
