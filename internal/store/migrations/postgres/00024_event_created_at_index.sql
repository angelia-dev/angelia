-- Index for the delivery list filters since and until (story #307): the twin
-- of SQLite 00024. ListDeliveriesPage filters on the event's created_at and
-- orders by event seq, so the index is (created_at, seq). Additive only: the
-- migration creates one index and rewrites no row.

-- +goose Up
CREATE INDEX event_created_at_seq ON event (created_at, seq);

-- +goose Down
DROP INDEX event_created_at_seq;
