-- Index for the delivery list filters since and until (story #307, spec
-- docs/api.md GET /v1/deliveries). ListDeliveriesPage filters on the event's
-- created_at and orders by event seq, so the index is (created_at, seq): a
-- since/until window is one range scan, and the seq it needs for the order
-- and the cursor is in the index. The history prune's batch query
-- (created_at < before, by seq) can use it too. Additive only: the migration
-- creates one index and rewrites no row.

-- +goose Up
CREATE INDEX event_created_at_seq ON event (created_at, seq);

-- +goose Down
DROP INDEX event_created_at_seq;
