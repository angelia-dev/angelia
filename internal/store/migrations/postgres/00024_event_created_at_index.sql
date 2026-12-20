-- Index for the delivery list filters since and until (story #307): the twin
-- of SQLite 00024. ListDeliveriesPage filters on the event's created_at and
-- orders by event seq, so the index is (created_at, seq); the cost-based
-- planner drives the join from event through it when the window is selective,
-- so Postgres needs no separate windowed query (SQLite does). Additive only:
-- the migration creates one index and rewrites no row.
--
-- A plain CREATE INDEX blocks writes to event (new events wait) while it
-- builds. That takes well under a second at today's sizes; goose runs each
-- migration in a transaction, where CREATE INDEX CONCURRENTLY is not allowed.

-- +goose Up
CREATE INDEX event_created_at_seq ON event (created_at, seq);

-- +goose Down
DROP INDEX event_created_at_seq;
