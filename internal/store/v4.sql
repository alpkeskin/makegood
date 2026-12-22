-- Clients whose forward work is stopped; * is all of them.
CREATE TABLE stops (
  client     TEXT PRIMARY KEY,
  stopped_by TEXT NOT NULL,
  reason     TEXT NOT NULL,
  at         INTEGER NOT NULL -- unix nanoseconds
) STRICT;

-- What counts towards the daily limits of a client, one row per operation.
CREATE TABLE usage (
  transaction_id TEXT NOT NULL,
  operation_id   TEXT NOT NULL,
  client         TEXT NOT NULL,
  day            TEXT NOT NULL, -- 2026-12-22, in UTC
  operation      TEXT NOT NULL,
  amounts        TEXT NOT NULL, -- JSON, input field to number as text
  PRIMARY KEY (transaction_id, operation_id)
) STRICT;
CREATE INDEX usage_day ON usage (client, day);

PRAGMA user_version = 4;
