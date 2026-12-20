-- Owner labels of sinks and subscriptions (angelia-dev/spec#8, spec
-- docs/api.md item 63): who manages the row, for `angelia apply --prune -l`.
-- They are not the subscription's filter.labels, which select events.
-- Additive only: two columns with the default '{}', no row rewritten.

-- +goose Up
ALTER TABLE sink ADD COLUMN labels_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(labels_json));
ALTER TABLE subscription ADD COLUMN labels_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(labels_json));

-- +goose Down
ALTER TABLE subscription DROP COLUMN labels_json;
ALTER TABLE sink DROP COLUMN labels_json;
