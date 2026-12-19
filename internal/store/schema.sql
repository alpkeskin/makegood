CREATE TABLE transactions (
  id          TEXT PRIMARY KEY,
  owner       TEXT NOT NULL,
  key         TEXT NOT NULL,
  state       TEXT NOT NULL,
  version     INTEGER NOT NULL,
  due_at      INTEGER,          -- unix nanoseconds, when to look at it again
  final       INTEGER NOT NULL,
  last_hash   TEXT NOT NULL,    -- of its newest event
  data        TEXT NOT NULL
) STRICT;
CREATE UNIQUE INDEX transactions_key ON transactions (owner, key) WHERE key <> '';
CREATE INDEX transactions_due ON transactions (due_at) WHERE due_at IS NOT NULL;
CREATE INDEX transactions_active ON transactions (id) WHERE final = 0;

CREATE TABLE operations (
  transaction_id TEXT NOT NULL REFERENCES transactions (id),
  id             TEXT NOT NULL,
  position       INTEGER NOT NULL,
  name           TEXT NOT NULL,
  state          TEXT NOT NULL,
  data           TEXT NOT NULL,
  PRIMARY KEY (transaction_id, id)
) STRICT;

CREATE TABLE attempts (
  transaction_id TEXT NOT NULL,
  operation_id   TEXT NOT NULL,
  compensation   INTEGER NOT NULL,
  number         INTEGER NOT NULL,
  data           TEXT NOT NULL,
  PRIMARY KEY (transaction_id, operation_id, compensation, number),
  FOREIGN KEY (transaction_id, operation_id) REFERENCES operations (transaction_id, id)
) STRICT;

-- One row per value that a live or successful operation holds.
CREATE TABLE unique_values (
  name           TEXT NOT NULL,
  value          TEXT NOT NULL,
  transaction_id TEXT NOT NULL,
  operation_id   TEXT NOT NULL,
  PRIMARY KEY (name, value)
) STRICT;

-- Append-only. Each event hashes the one before it in its transaction.
CREATE TABLE events (
  seq            INTEGER PRIMARY KEY AUTOINCREMENT,
  transaction_id TEXT NOT NULL REFERENCES transactions (id),
  operation_id   TEXT NOT NULL,
  type           TEXT NOT NULL,
  time           TEXT NOT NULL,
  data           TEXT NOT NULL,
  hash           TEXT NOT NULL
) STRICT;
CREATE INDEX events_transaction ON events (transaction_id, seq);

PRAGMA user_version = 1;
