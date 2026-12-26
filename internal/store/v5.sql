-- For SQLite and Postgres.
-- What an operation does, for whom: the same for the same work under another key.
ALTER TABLE operations ADD COLUMN call_hash TEXT NOT NULL DEFAULT '';
CREATE INDEX operations_call ON operations (call_hash, transaction_id) WHERE call_hash <> '';

-- How sweep knew that something is a duplicate: check or inventory.
ALTER TABLE findings ADD COLUMN matched_by TEXT NOT NULL DEFAULT '';
