-- What makegood created, kept after retention erased the details, so that
-- sweep can tell its own resources from others.
CREATE TABLE resources (
  name           TEXT NOT NULL,
  id             TEXT NOT NULL,
  transaction_id TEXT NOT NULL,
  operation_id   TEXT NOT NULL,
  state          TEXT NOT NULL,    -- live or undone
  updated_at     INTEGER NOT NULL, -- unix nanoseconds
  checked_at     INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (transaction_id, operation_id)
) STRICT;
CREATE INDEX resources_name ON resources (name, id);
CREATE INDEX resources_due ON resources (name, checked_at);

INSERT INTO resources (name, id, transaction_id, operation_id, state, updated_at)
  SELECT name, id, transaction_id, operation_id, state, 0 FROM (
    SELECT o.name, CAST(o.data ->> ('$.output.' || substr(o.data ->> '$.definition.main.check.found', 8)) AS TEXT) AS id,
      o.transaction_id, o.id AS operation_id, CASE o.state WHEN 'COMPENSATED' THEN 'undone' ELSE 'live' END AS state
    FROM operations o
    WHERE o.state IN ('SUCCEEDED', 'COMPENSATING', 'COMPENSATION_FAILED', 'COMPENSATED') AND o.data ->> '$.definition.main.check.found' LIKE 'output.%')
  WHERE coalesce(id, '') <> '';

-- What sweep found, and what people decided about it.
CREATE TABLE findings (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  kind             TEXT NOT NULL,    -- still_there, missing, unknown or duplicate
  operation        TEXT NOT NULL,
  resource_id      TEXT NOT NULL,
  other_id         TEXT NOT NULL,
  transaction_id   TEXT NOT NULL,
  operation_id     TEXT NOT NULL,
  state            TEXT NOT NULL,    -- pending, open, resolved or gone
  open_seq         INTEGER NOT NULL, -- the order in which findings opened, 0 before
  first_seen       INTEGER NOT NULL, -- unix nanoseconds
  last_seen        INTEGER NOT NULL,
  decision         TEXT NOT NULL,
  decided_by       TEXT NOT NULL,
  decided_at       INTEGER NOT NULL,
  undo_transaction TEXT NOT NULL,
  UNIQUE (kind, operation, resource_id)
) STRICT;
CREATE INDEX findings_open ON findings (open_seq) WHERE open_seq > 0;

PRAGMA user_version = 3;
