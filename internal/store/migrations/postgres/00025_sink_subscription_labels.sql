-- Owner labels of sinks and subscriptions (angelia-dev/spec#8): the twin of
-- SQLite 00025, mapped like watch.labels_json in 00020 (TEXT COLLATE "C").
-- Additive only: two columns with the default '{}', no row rewritten.

-- +goose Up
ALTER TABLE sink ADD COLUMN labels_json TEXT COLLATE "C" NOT NULL DEFAULT '{}' CHECK (labels_json::json IS NOT NULL);
ALTER TABLE subscription ADD COLUMN labels_json TEXT COLLATE "C" NOT NULL DEFAULT '{}' CHECK (labels_json::json IS NOT NULL);

-- +goose Down
ALTER TABLE subscription DROP COLUMN labels_json;
ALTER TABLE sink DROP COLUMN labels_json;
