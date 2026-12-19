BEGIN;
CREATE TABLE greeting (id integer PRIMARY KEY, text text NOT NULL);
INSERT INTO greeting VALUES (1, 'stored in the database');
COMMIT;
