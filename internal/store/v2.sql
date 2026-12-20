-- People, what they decided, and where notifications stand.
CREATE TABLE users (
  name TEXT PRIMARY KEY,
  data TEXT NOT NULL
) STRICT;

-- Decisions of people and changes to accounts. It repeats names, so it can still
-- be read after the details of a transaction were erased.
CREATE TABLE audit (
  seq            INTEGER PRIMARY KEY AUTOINCREMENT,
  time           INTEGER NOT NULL, -- unix milliseconds
  actor          TEXT NOT NULL,
  type           TEXT NOT NULL,
  transaction_id TEXT NOT NULL,    -- empty for accounts
  task           TEXT NOT NULL,
  operation_id   TEXT NOT NULL,
  operation      TEXT NOT NULL,
  data           TEXT NOT NULL
) STRICT;
INSERT INTO audit (time, actor, type, transaction_id, task, operation_id, operation, data)
  SELECT CAST(round((julianday(e.time) - 2440587.5) * 86400000) AS INTEGER), e.data ->> '$.by', e.type, t.id, t.key, e.operation_id, coalesce(o.name, ''), e.data
  FROM events e JOIN transactions t ON t.id = e.transaction_id LEFT JOIN operations o ON o.transaction_id = t.id AND o.id = e.operation_id
  WHERE e.data ->> '$.by' IS NOT NULL
    AND NOT (e.data ->> '$.by' = t.owner AND e.type IN ('transaction.committed', 'transaction.stop_requested')) ORDER BY e.seq;

-- Slack channels that admins added. The address in it is a secret.
CREATE TABLE channels (
  name TEXT PRIMARY KEY,
  data TEXT NOT NULL
) STRICT;

-- How far each notification channel has read the events.
CREATE TABLE cursors (
  name TEXT PRIMARY KEY,
  data TEXT NOT NULL
) STRICT;

UPDATE transactions SET data = json_set(data, '$.waiting_since', data ->> '$.last_activity')
  WHERE state IN ('WAITING', 'REQUIRES_ATTENTION');

ALTER TABLE transactions ADD COLUMN erased INTEGER NOT NULL DEFAULT 0;
CREATE INDEX transactions_erasable ON transactions (id) WHERE final = 1 AND erased = 0;

PRAGMA user_version = 2;
