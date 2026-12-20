-- Index for the delivery list filters since and until (story #307, spec
-- docs/api.md GET /v1/deliveries). A delivery list with a window runs
-- ListDeliveriesPageWindow, which filters on the event's created_at, orders
-- by event seq and drives the join from event, so the index is
-- (created_at, seq): the window is one range scan, and the seq it needs for
-- the order and the cursor is in the index (EXPLAIN QUERY PLAN pinned by
-- TestListDeliveriesPageWindowUsesTheCreatedAtIndex). The history prune's batch query
-- (created_at < before, by seq) can use it too. Additive only: the migration
-- creates one index and rewrites no row.

-- +goose Up
CREATE INDEX event_created_at_seq ON event (created_at, seq);

-- +goose Down
DROP INDEX event_created_at_seq;
