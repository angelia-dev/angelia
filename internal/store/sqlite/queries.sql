-- name: CreateTarget :exec
INSERT INTO target (id, kind, coordinates_json, fetch_state_json, last_checked_at, next_check_at, error_count, interval_ms, source_kind)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetTargetByCoordinates :one
SELECT * FROM target WHERE kind = ? AND coordinates_json = ?;

-- name: SetTargetInterval :execrows
UPDATE target SET interval_ms = ?, next_check_at = ? WHERE id = ?;

-- name: DeleteTargetVersions :exec
DELETE FROM version WHERE target_id = ?;

-- name: DeleteTargetIfUnused :execrows
DELETE FROM target WHERE target.id = ? AND NOT EXISTS (SELECT 1 FROM watch w WHERE w.target_id = target.id);

-- name: GetTarget :one
SELECT * FROM target WHERE id = ?;

-- name: UpdateTargetState :execrows
UPDATE target
SET fetch_state_json = ?, last_checked_at = ?, next_check_at = ?, error_count = ?
WHERE id = ?;

-- name: CreateWatch :exec
INSERT INTO watch (id, target_id, policy_json, labels_json, baseline_done, name, managed_by, interval_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateWatchConfig :execrows
UPDATE watch SET target_id = ?, policy_json = ?, labels_json = ?, interval_ms = ? WHERE id = ?;

-- name: ResetWatchBaseline :execrows
UPDATE watch SET baseline_done = 0 WHERE id = ?;

-- name: CountWatches :one
SELECT count(*) FROM watch;

-- name: ListWatchesManagedBy :many
SELECT * FROM watch WHERE managed_by = ? ORDER BY name;

-- name: GetWatch :one
SELECT * FROM watch WHERE id = ?;

-- name: ListWatchesByTarget :many
SELECT * FROM watch WHERE target_id = ? ORDER BY id;

-- name: MarkBaselineDone :execrows
UPDATE watch SET baseline_done = 1 WHERE id = ?;

-- name: DeleteWatch :execrows
DELETE FROM watch WHERE id = ?;

-- name: AddVersion :execrows
INSERT INTO version (target_id, raw, normalized, published_at, prerelease, yanked, first_seen_at, removed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (target_id, raw) DO NOTHING;

-- name: UpdateVersionState :execrows
UPDATE version SET yanked = ?, removed_at = ? WHERE target_id = ? AND raw = ?;

-- name: ListVersions :many
SELECT * FROM version WHERE target_id = ? ORDER BY first_seen_at, raw;

-- name: CreateSink :exec
INSERT INTO sink (id, kind, config_json, name, managed_by, labels_json) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateSink :execrows
UPDATE sink SET kind = ?, config_json = ?, labels_json = ? WHERE id = ?;

-- name: ListSinksManagedBy :many
SELECT * FROM sink WHERE managed_by = ? ORDER BY name;

-- name: DeleteSink :execrows
DELETE FROM sink WHERE id = ?;

-- name: CreateSubscription :exec
INSERT INTO subscription (id, filter_json, sink_id, template, name, managed_by, policy_json, labels_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateSubscription :execrows
UPDATE subscription SET filter_json = ?, sink_id = ?, template = ?, policy_json = ?, labels_json = ? WHERE id = ?;

-- name: ListSubscriptionsManagedBy :many
SELECT * FROM subscription WHERE managed_by = ? ORDER BY name;

-- name: ListSubscriptions :many
SELECT * FROM subscription ORDER BY id;

-- name: FailPendingDeliveries :execrows
UPDATE delivery SET status = 'dead', last_error = ?, next_attempt_at = NULL
WHERE subscription_id = ? AND status = 'pending';

-- A held delivery is pending and held_until is still ahead.
-- name: ListHeldDeliveries :many
SELECT * FROM delivery
WHERE subscription_id = ? AND status = 'pending' AND held_until > ?
ORDER BY id;

-- The held queries only touch a delivery that is still held at now.
-- name: ReleaseHeldDelivery :execrows
UPDATE delivery SET held_until = NULL, next_attempt_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND status = 'pending' AND held_until > sqlc.arg(now);

-- name: RescheduleHeldDelivery :execrows
UPDATE delivery SET held_until = sqlc.arg(until), next_attempt_at = sqlc.arg(until)
WHERE id = sqlc.arg(id) AND status = 'pending' AND held_until > sqlc.arg(now);

-- name: FailHeldDelivery :execrows
UPDATE delivery SET status = 'dead', last_error = sqlc.arg(reason), next_attempt_at = NULL, held_until = NULL
WHERE id = sqlc.arg(id) AND status = 'pending' AND held_until > sqlc.arg(now);

-- A yank cancels the deliveries of the original event that are still held
-- (ADR 0014 section 4, ADR 0018).
-- name: DeleteHeldDeliveriesOfEvent :execrows
DELETE FROM delivery
WHERE event_id = sqlc.arg(event_id) AND status = 'pending' AND held_until > sqlc.arg(now);

-- name: DeleteSubscription :execrows
DELETE FROM subscription WHERE id = ?;

-- name: CreateEvent :exec
INSERT INTO event (id, watch_id, type, payload_json, created_at, ref_event_id) VALUES (?, ?, ?, ?, ?, ?);

-- The expression is the one of the event_watch_subject index (00009).
-- name: GetLatestEventBySubject :one
SELECT * FROM event
WHERE watch_id = sqlc.arg(watch_id) AND json_extract(payload_json, '$.subject') = sqlc.arg(subject)
  AND type IN (sqlc.slice(types))
ORDER BY seq DESC LIMIT 1;

-- name: ListEventsAfter :many
SELECT * FROM event WHERE seq > ? ORDER BY seq LIMIT ?;

-- Newest first, for GET /v1/events?order=desc (story #274).
-- name: ListEventsBefore :many
SELECT * FROM event WHERE seq < ? ORDER BY seq DESC LIMIT ?;

-- name: CreateDelivery :exec
INSERT INTO delivery (id, event_id, subscription_id, status, attempts, next_attempt_at, last_error,
                      held_until, hold_started_at, hold_watch_cooldown_ms, hold_prerelease, hold_watch_id, hold_raw, hold_input,
                      traceparent)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListDeliveries :many
SELECT * FROM delivery WHERE event_id = ? ORDER BY id;

-- name: PruneBatchEnd :many
-- It scans by seq from after_seq and stops at batch matches, or reads
-- event_created_at_seq (migration 00024) when the planner prefers it. That is
-- fine for a periodic job, not for a hot path.
SELECT seq FROM event WHERE seq > sqlc.arg(after_seq) AND created_at < sqlc.arg(before) ORDER BY seq LIMIT sqlc.arg(batch);

-- name: PruneDeliveries :execrows
DELETE FROM delivery
WHERE status IN ('delivered', 'dead')
  AND event_id IN (
    SELECT e.id FROM event e
    WHERE e.seq > sqlc.arg(after_seq) AND e.seq <= sqlc.arg(up_to_seq) AND e.created_at < sqlc.arg(before)
      AND NOT EXISTS (
        SELECT 1 FROM delivery p WHERE p.event_id = e.id AND p.status IN ('pending', 'in_flight')
      )
  );

-- name: PruneEvents :execrows
DELETE FROM event
WHERE seq > sqlc.arg(after_seq) AND seq <= sqlc.arg(up_to_seq) AND created_at < sqlc.arg(before)
  AND NOT EXISTS (SELECT 1 FROM delivery d WHERE d.event_id = event.id);

-- Kept current by the event_prune_seq trigger (00013).
-- name: HighestPrunedSeq :one
SELECT highest_pruned_seq FROM event_prune WHERE id = 1;

-- name: DeleteExpiredLease :exec
DELETE FROM lease WHERE name = ? AND expires_at <= ?;

-- name: AcquireLease :execrows
INSERT INTO lease (name, holder, expires_at) VALUES (?, ?, ?)
ON CONFLICT (name) DO UPDATE SET expires_at = excluded.expires_at
WHERE lease.holder = excluded.holder;

-- name: ReleaseLease :exec
DELETE FROM lease WHERE name = ? AND holder = ?;

-- Due targets that no unexpired lease covers ('target:' || id, see
-- store.TargetLeaseName), oldest due first. Postgres will use
-- FOR UPDATE SKIP LOCKED here instead.
-- name: ListLeasableDueTargets :many
SELECT * FROM target
WHERE next_check_at <= sqlc.arg(now)
  AND NOT EXISTS (
    SELECT 1 FROM lease
    WHERE lease.name = 'target:' || target.id AND lease.expires_at > sqlc.arg(now)
  )
ORDER BY next_check_at, id
LIMIT sqlc.arg(max_rows);

-- name: CountLeasableDueTargets :one
SELECT count(*) FROM target
WHERE next_check_at <= sqlc.arg(now)
  AND NOT EXISTS (
    SELECT 1 FROM lease
    WHERE lease.name = 'target:' || target.id AND lease.expires_at > sqlc.arg(now)
  );

-- name: HasLeasableDueTargets :one
SELECT EXISTS (
  SELECT 1 FROM target
  WHERE next_check_at <= sqlc.arg(now)
    AND NOT EXISTS (
      SELECT 1 FROM lease
      WHERE lease.name = 'target:' || target.id AND lease.expires_at > sqlc.arg(now)
    )
);

-- The target write of a check, fenced by its lease: it only applies while
-- holder still owns an unexpired lease named lease_name.
-- name: UpdateTargetStateLeased :execrows
UPDATE target
SET fetch_state_json = sqlc.arg(fetch_state_json), last_checked_at = sqlc.arg(last_checked_at),
    next_check_at = sqlc.arg(next_check_at), error_count = sqlc.arg(error_count)
WHERE id = sqlc.arg(id)
  AND EXISTS (
    SELECT 1 FROM lease
    WHERE lease.name = sqlc.arg(lease_name) AND lease.holder = sqlc.arg(holder)
      AND lease.expires_at > sqlc.arg(now)
  );

-- name: TargetExists :one
SELECT EXISTS (SELECT 1 FROM target WHERE id = ?);

-- name: DeleteExpiredTargetLeases :execrows
DELETE FROM lease WHERE name LIKE 'target:%' AND expires_at <= ?;

-- name: AddPendingRelease :execrows
INSERT INTO pending_release (watch_id, target_id, raw, held_at, release_json)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (watch_id, target_id, raw) DO NOTHING;

-- name: ListPendingReleases :many
-- Rows of watches that moved to another target are left out.
SELECT p.watch_id, p.target_id, p.raw, p.held_at, p.release_json, v.yanked, v.removed_at
FROM pending_release p
JOIN watch w ON w.id = p.watch_id AND w.target_id = p.target_id
JOIN version v ON v.target_id = p.target_id AND v.raw = p.raw
WHERE p.target_id = ?
ORDER BY p.watch_id, p.held_at, p.raw;

-- name: DeletePendingRelease :execrows
DELETE FROM pending_release WHERE watch_id = ? AND target_id = ? AND raw = ?;

-- name: DeletePendingReleasesOfWatch :execrows
DELETE FROM pending_release WHERE watch_id = ?;

-- Dispatcher (story #107, ADR 0017). A delivery is due when it is pending
-- and its next_attempt_at has passed (NULL counts as due), or when it is in
-- flight under no unexpired lease: its holder crashed or stalled, so it is
-- sent again (at-least-once). Oldest due first: ORDER BY next_attempt_at, id,
-- NULLs first. Postgres will use FOR UPDATE SKIP LOCKED here instead.
--
-- The three kinds of due row are three disjoint branches, each read in order
-- from delivery_status_next_attempt_at_id and cut at max_rows; the outer
-- ORDER BY merges at most 3 * max_rows rows. The rows it returns are the ones
-- a single ORDER BY over the OR of the branches would return, in the same
-- order, but a lease no longer sorts the whole due backlog (story #232).
-- The in_flight branch walks every in-flight row, skipping those under a live
-- lease, so its cost grows with the number of deliveries in flight (bounded
-- by the dispatcher workers of all instances), not with the backlog: about
-- 0.27 ms with 16 in flight, 1.5 ms with 1,000 and 8.4 ms with 5,000 at 20k
-- pending.
-- name: ListLeasableDueDeliveries :many
SELECT id FROM (
  SELECT * FROM (
    SELECT d.id, d.next_attempt_at FROM delivery d
    WHERE d.status = 'pending' AND d.next_attempt_at IS NULL
      AND NOT EXISTS (
        SELECT 1 FROM lease
        WHERE lease.name = 'delivery:' || d.id AND lease.expires_at > sqlc.arg(now)
      )
    ORDER BY d.next_attempt_at, d.id
    LIMIT sqlc.arg(max_rows)
  )
  UNION ALL
  SELECT * FROM (
    SELECT d.id, d.next_attempt_at FROM delivery d
    WHERE d.status = 'pending' AND d.next_attempt_at <= sqlc.arg(now)
      AND NOT EXISTS (
        SELECT 1 FROM lease
        WHERE lease.name = 'delivery:' || d.id AND lease.expires_at > sqlc.arg(now)
      )
    ORDER BY d.next_attempt_at, d.id
    LIMIT sqlc.arg(max_rows)
  )
  UNION ALL
  SELECT * FROM (
    SELECT d.id, d.next_attempt_at FROM delivery d
    WHERE d.status = 'in_flight'
      AND NOT EXISTS (
        SELECT 1 FROM lease
        WHERE lease.name = 'delivery:' || d.id AND lease.expires_at > sqlc.arg(now)
      )
    ORDER BY d.next_attempt_at, d.id
    LIMIT sqlc.arg(max_rows)
  )
)
ORDER BY next_attempt_at, id
LIMIT sqlc.arg(max_rows);

-- name: HasLeasableDueDeliveries :one
SELECT EXISTS (
  SELECT 1 FROM delivery d
  WHERE ((d.status = 'pending' AND d.next_attempt_at <= sqlc.arg(now))
         OR (d.status = 'pending' AND d.next_attempt_at IS NULL)
         OR d.status = 'in_flight')
    AND NOT EXISTS (
      SELECT 1 FROM lease
      WHERE lease.name = 'delivery:' || d.id AND lease.expires_at > sqlc.arg(now)
    )
);

-- Every lease of a delivery counts as an attempt, so an attempt cut short
-- by a crash counts too.
-- name: StartDeliveryAttempt :one
UPDATE delivery SET status = 'in_flight', attempts = attempts + 1
WHERE id = ?
RETURNING *;

-- name: GetEvent :one
SELECT * FROM event WHERE id = ?;

-- name: GetSubscription :one
SELECT * FROM subscription WHERE id = ?;

-- name: GetSink :one
SELECT * FROM sink WHERE id = ?;

-- The end of an attempt, fenced by its lease: it applies only while holder
-- still owns the lease row, expired or not, and the row is still at this
-- attempt. Leasing replaces the row and counts a new attempt, so a holder
-- whose delivery was taken over (by another holder or by itself, after its
-- lease expired) writes nothing.
-- name: FinishLeasedDelivery :execrows
UPDATE delivery
SET status = sqlc.arg(status), next_attempt_at = sqlc.arg(next_attempt_at), last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND status = 'in_flight' AND attempts = sqlc.arg(attempt)
  AND EXISTS (
    SELECT 1 FROM lease WHERE lease.name = sqlc.arg(lease_name) AND lease.holder = sqlc.arg(holder)
  );

-- name: CountDeliveriesByStatus :many
SELECT status, count(*) AS n FROM delivery GROUP BY status;

-- name: SubscriptionGeneration :one
SELECT generation FROM subscription_generation WHERE id = 1;

-- REST API (story #71). Additive: reads by name and by page, and replay.
-- Rows without a name cannot be addressed through the API and are left out
-- of its lists.

-- name: ListNamedWatchesPage :many
SELECT * FROM watch
WHERE name IS NOT NULL
  AND (name > sqlc.arg(after_name) OR (name = sqlc.arg(after_name) AND id > sqlc.arg(after_id)))
ORDER BY name, id
LIMIT sqlc.arg(max_rows);

-- name: GetWatchByName :one
SELECT * FROM watch WHERE name = ?;

-- name: ListNamedSinksPage :many
SELECT * FROM sink
WHERE name IS NOT NULL
  AND (name > sqlc.arg(after_name) OR (name = sqlc.arg(after_name) AND id > sqlc.arg(after_id)))
ORDER BY name, id
LIMIT sqlc.arg(max_rows);

-- name: GetSinkByName :one
SELECT * FROM sink WHERE name = ?;

-- name: ListNamedSubscriptionsPage :many
SELECT * FROM subscription
WHERE name IS NOT NULL
  AND (name > sqlc.arg(after_name) OR (name = sqlc.arg(after_name) AND id > sqlc.arg(after_id)))
ORDER BY name, id
LIMIT sqlc.arg(max_rows);

-- name: GetSubscriptionByName :one
SELECT * FROM subscription WHERE name = ?;

-- name: ListSubscriptionsBySink :many
SELECT * FROM subscription WHERE sink_id = ? ORDER BY name, id;

-- name: GetDelivery :one
SELECT * FROM delivery WHERE id = ?;

-- name: HasEventsAfter :one
SELECT EXISTS (SELECT 1 FROM event WHERE seq > ?);

-- Newest event first, then by delivery id. all_subscriptions true ignores
-- subscription_ids.
-- name: ListDeliveriesPage :many
SELECT sqlc.embed(d), e.seq AS event_seq
FROM delivery d JOIN event e ON e.id = d.event_id
WHERE d.status IN (SELECT value FROM json_each(sqlc.arg(statuses_json)))
  AND (CAST(sqlc.arg(subscription_ids_json) AS TEXT) = 'null'
       OR d.subscription_id IN (SELECT value FROM json_each(sqlc.arg(subscription_ids_json))))
  AND (CAST(sqlc.arg(event_id) AS TEXT) = '' OR d.event_id = sqlc.arg(event_id))
  AND (e.seq < sqlc.arg(before_seq) OR (e.seq = sqlc.arg(before_seq) AND d.id > sqlc.arg(before_id)))
  AND e.created_at >= sqlc.arg(since_ms) AND e.created_at < sqlc.arg(until_ms)
ORDER BY e.seq DESC, d.id
LIMIT sqlc.arg(max_rows);

-- ListDeliveriesPage with a since/until window. The event table drives the
-- join (CROSS JOIN fixes the loop order in SQLite), so the window is one range
-- scan of event_created_at_seq (migration 00024) and each event's deliveries
-- come from the (event_id, subscription_id) unique index. The planner does not
-- pick that order for ListDeliveriesPage on its own: it starts from the status
-- index and reads every delivery. The filters, the order and the parameters
-- are the same, so both queries return the same rows and the Go code converts
-- one parameter struct into the other.
-- name: ListDeliveriesPageWindow :many
SELECT sqlc.embed(d), e.seq AS event_seq
FROM event e CROSS JOIN delivery d
WHERE d.event_id = e.id
  AND d.status IN (SELECT value FROM json_each(sqlc.arg(statuses_json)))
  AND (CAST(sqlc.arg(subscription_ids_json) AS TEXT) = 'null'
       OR d.subscription_id IN (SELECT value FROM json_each(sqlc.arg(subscription_ids_json))))
  AND (CAST(sqlc.arg(event_id) AS TEXT) = '' OR d.event_id = sqlc.arg(event_id))
  AND (e.seq < sqlc.arg(before_seq) OR (e.seq = sqlc.arg(before_seq) AND d.id > sqlc.arg(before_id)))
  AND e.created_at >= sqlc.arg(since_ms) AND e.created_at < sqlc.arg(until_ms)
ORDER BY e.seq DESC, d.id
LIMIT sqlc.arg(max_rows);

-- name: ListReplayCandidates :many
SELECT sqlc.embed(d), e.seq AS event_seq, e.payload_json
FROM delivery d JOIN event e ON e.id = d.event_id
WHERE d.status IN (SELECT value FROM json_each(sqlc.arg(statuses_json)))
  AND (CAST(sqlc.arg(event_id) AS TEXT) = '' OR d.event_id = sqlc.arg(event_id))
  AND (CAST(sqlc.arg(subscription_id) AS TEXT) = '' OR d.subscription_id = sqlc.arg(subscription_id))
ORDER BY e.seq, d.id;

-- A replay keeps attempts and last_error, and starts a new retry budget from
-- the current attempts (spec docs/api.md decision 28).
-- name: ReplayDelivery :execrows
UPDATE delivery SET status = 'pending', next_attempt_at = sqlc.arg(now), held_until = NULL,
    replay_base_attempts = attempts
WHERE id = sqlc.arg(id) AND status IN ('dead', 'delivered');

-- Stored secrets (story #75, ADR 0024 section 6).

-- name: CreateSecret :exec
INSERT INTO secret (id, name, hosts_json, key_id, ciphertext, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, 1, ?, ?);

-- An update fenced by the row's revision (ADR 0024 section 5): it writes only
-- while the row is still at the revision the caller read, and increments it.
-- name: UpdateSecret :execrows
UPDATE secret SET hosts_json = ?, key_id = ?, ciphertext = ?, updated_at = ?, revision = revision + 1
WHERE id = ? AND revision = ?;

-- name: DeleteSecret :execrows
DELETE FROM secret WHERE id = ?;

-- name: GetSecretByName :one
SELECT * FROM secret WHERE name = ?;

-- name: GetSecret :one
SELECT * FROM secret WHERE id = ?;

-- name: ListSecrets :many
SELECT * FROM secret ORDER BY name;

-- name: CountSecretsByKeyID :many
SELECT key_id, COUNT(*) AS n FROM secret GROUP BY key_id ORDER BY key_id;

-- name: ListTargetSources :many
SELECT kind, source_kind, count(*) AS targets FROM target GROUP BY kind, source_kind ORDER BY kind, source_kind;

-- name: ListTargetDemand :many
SELECT kind, interval_ms, count(*) AS targets FROM target GROUP BY kind, interval_ms ORDER BY kind, interval_ms;

-- Named consumers (story #79-B).

-- name: CreateConsumer :exec
INSERT INTO consumer (id, name, filter_json, acked_seq, acked_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: UpdateConsumerFilter :execrows
UPDATE consumer SET filter_json = ?, updated_at = ? WHERE id = ?;

-- name: DeleteConsumer :execrows
DELETE FROM consumer WHERE id = ?;

-- name: GetConsumerByName :one
SELECT * FROM consumer WHERE name = ?;

-- name: ListConsumersPage :many
SELECT * FROM consumer
WHERE name > sqlc.arg(after_name) OR (name = sqlc.arg(after_name) AND id > sqlc.arg(after_id))
ORDER BY name, id
LIMIT sqlc.arg(max_rows);

-- One statement, so concurrent acks never move the cursor back. A lower or
-- equal seq changes nothing, acked_at included. An ack never changes
-- updated_at, the time of the last filter change (spec schema Consumer).
-- name: AckConsumer :one
UPDATE consumer SET
    acked_at   = CASE WHEN sqlc.arg(seq) > acked_seq THEN sqlc.arg(now) ELSE acked_at END,
    acked_seq  = max(acked_seq, sqlc.arg(seq))
WHERE name = sqlc.arg(name)
RETURNING *;

-- The highest seq ever committed: the log's newest event or, when pruning
-- removed it, the highest pruned seq.
-- name: MaxEventSeq :one
SELECT CAST(max(coalesce((SELECT max(seq) FROM event), 0),
                coalesce((SELECT highest_pruned_seq FROM event_prune WHERE id = 1), 0)) AS INTEGER);

-- API tokens (story #72, ADR 0030 T3). Every write is one statement: the
-- races (same active name, same id) end on the primary key and the partial
-- unique index, never on a lock.

-- name: CreateAPIToken :exec
INSERT INTO api_token (id, name, scope, hash, created_at, created_by, expires_at, last_used_at, revoked_at, revoked_by)
VALUES (?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL);

-- name: GetAPIToken :one
SELECT * FROM api_token WHERE id = ?;

-- name: ListAPITokensPage :many
SELECT * FROM api_token WHERE id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: ListActiveAPITokensPage :many
SELECT * FROM api_token WHERE id > sqlc.arg(after_id) AND revoked_at IS NULL ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: CountAPITokens :one
SELECT count(*) FROM api_token;

-- name: CountActiveAdminTokens :one
SELECT count(*) FROM api_token
WHERE scope = 'admin' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > CAST(sqlc.arg(now) AS INTEGER));

-- name: RevokeAPIToken :execrows
UPDATE api_token SET revoked_at = CAST(sqlc.arg(revoked_at) AS INTEGER), revoked_by = CAST(sqlc.arg(revoked_by) AS TEXT)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- last_used_at only moves forward. SQLite's max() of a NULL is NULL, hence
-- the coalesce.
-- name: TouchAPIToken :exec
UPDATE api_token SET last_used_at = max(coalesce(last_used_at, 0), CAST(sqlc.arg(used_at) AS INTEGER))
WHERE id = sqlc.arg(id);

-- Browser sessions of the admin UI and identity pins (story #262, ADR 0033 section 5).
-- Every write is one statement, like the API tokens'.

-- name: CreateUISession :exec
INSERT INTO ui_session (id, hash, provider, subject, login, name, avatar_url, user_agent, created_at, last_seen_at, expires_at, revoked_at, revoked_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL);

-- name: GetUISession :one
SELECT * FROM ui_session WHERE id = ?;

-- name: ListUISessionsPage :many
SELECT * FROM ui_session WHERE id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(max_rows);

-- Active: not revoked, not past expires_at, used after idle_since.
-- name: ListActiveUISessionsPage :many
SELECT * FROM ui_session
WHERE id > sqlc.arg(after_id) AND revoked_at IS NULL
  AND expires_at > CAST(sqlc.arg(now) AS INTEGER) AND last_seen_at > CAST(sqlc.arg(idle_since) AS INTEGER)
ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: RevokeUISession :execrows
UPDATE ui_session SET revoked_at = CAST(sqlc.arg(revoked_at) AS INTEGER), revoked_by = CAST(sqlc.arg(revoked_by) AS TEXT)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- last_seen_at only moves forward.
-- name: TouchUISession :exec
UPDATE ui_session SET last_seen_at = max(last_seen_at, CAST(sqlc.arg(seen_at) AS INTEGER))
WHERE id = sqlc.arg(id);

-- Deletes up to batch sessions that ended before the cutoff: expired, or
-- revoked (story #307). The history prune calls it until fewer than batch go.
-- name: PruneUISessions :execrows
DELETE FROM ui_session WHERE id IN (
  SELECT id FROM ui_session
  WHERE expires_at < CAST(sqlc.arg(before) AS INTEGER) OR revoked_at < CAST(sqlc.arg(before) AS INTEGER)
  ORDER BY id LIMIT sqlc.arg(batch)
);

-- A pin is written once: a second pin of the same login keeps the first.
-- name: InsertUIIdentityPin :exec
INSERT INTO ui_identity_pin (provider, login, subject, pinned_at) VALUES (?, ?, ?, ?)
ON CONFLICT (provider, login) DO NOTHING;

-- name: GetUIIdentityPin :one
SELECT subject FROM ui_identity_pin WHERE provider = ? AND login = ?;

-- name: AdoptWatch :execrows
UPDATE watch SET managed_by = 'api' WHERE id = ? AND managed_by = 'file';

-- name: AdoptSink :execrows
UPDATE sink SET managed_by = 'api' WHERE id = ? AND managed_by = 'file';

-- name: AdoptSubscription :execrows
UPDATE subscription SET managed_by = 'api' WHERE id = ? AND managed_by = 'file';

-- name: RecordAdoption :exec
INSERT INTO adoption (kind, name, adopted_at) VALUES (?, ?, ?)
ON CONFLICT (kind, name) DO UPDATE SET adopted_at = excluded.adopted_at;

-- name: ListAdoptions :many
SELECT * FROM adoption ORDER BY kind, name;

-- name: DeleteAdoption :execrows
DELETE FROM adoption WHERE kind = ? AND name = ?;

-- `angelia restore` (issue #324). These name only the columns they need, so
-- that they also run on an older snapshot, which restore does not migrate.

-- name: CountUsableAPITokens :one
SELECT count(*) FROM api_token
WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > CAST(sqlc.arg(now) AS INTEGER));

-- name: CountUsableUISessions :one
SELECT count(*) FROM ui_session
WHERE revoked_at IS NULL AND expires_at > sqlc.arg(now)
  AND last_seen_at > sqlc.arg(idle_since) AND created_at > sqlc.arg(created_since);

-- name: RevokeAllUISessions :exec
UPDATE ui_session SET revoked_at = CAST(sqlc.arg(revoked_at) AS INTEGER), revoked_by = CAST(sqlc.arg(revoked_by) AS TEXT)
WHERE revoked_at IS NULL;
