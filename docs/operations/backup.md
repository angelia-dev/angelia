# Backup and restore

What to back up:

1. **The database** (`database.dsn`): watches, sinks, subscriptions, versions, events, deliveries, API
   tokens and the stored secrets, encrypted.
2. **The secrets key** (`secrets.key_file`, or the value of `ANGELIA_SECRETS_KEY`), and any
   `secrets.previous_key_files`. **The key is not in the database.** A database backup without its key
   cannot decrypt the stored secrets; keep the two apart, so that one stolen backup does not expose
   them. See [Stored secrets](../configuration.md#the-key).
3. Your configuration files (`angelia.yaml`, watch files), usually already in version control.

## SQLite

```
angelia backup  --out FILE                [--config FILE]
angelia restore --from FILE [--force] [--revoke-sessions] [--config FILE]
```

Both commands read `database.dsn` from the instance configuration (`--config` or `ANGELIA_CONFIG`).

**`angelia backup`** writes a consistent snapshot of the database to a new file with SQLite's
`VACUUM INTO`. It runs **while `angelia serve` runs**: the snapshot is one read transaction, and the
server keeps writing (WAL mode). The command never overwrites a file, and never creates the database.
The snapshot is created with mode `0600`, owned by the user running the command (it holds the
encrypted secrets and the API token hashes), and synced to disk with its directory. Run `backup` and
`restore` as the service user, so that `serve` can read the restored file.
After writing, it opens the snapshot read-only and runs `PRAGMA integrity_check`; a snapshot that fails
is removed and the command fails. Do not copy the `.db` file by hand while the server runs: without
its `-wal` file the copy can miss recent writes or be inconsistent.

**`angelia restore`** replaces the database with a snapshot. It is **offline**: stop `angelia serve`
first. The command refuses a database that another process has open (it tries an exclusive lock
without waiting). It checks the snapshot before touching anything:

- `PRAGMA integrity_check` passes and the file is an Angelia database (it has a schema version);
- the snapshot has no `-wal` file of its own (restore a file made by `angelia backup`);
- its schema version is no newer than the binary's. An older one is fine: the next `serve` migrates it.

An existing database is replaced only with `--force`. The snapshot is copied to a temporary file next
to the database, synced, and renamed over it; the old database's `-wal` and `-shm` files are removed
first, so they cannot be replayed onto the restored file. The new file keeps the old database's mode.
The lock check only covers the moment it runs: keep `serve` stopped until the restore has finished.
Then start `angelia serve` again.

Restore the secrets key that was in use when the snapshot was taken. If the key has been rotated since,
keep the old key in `secrets.previous_key_files` until `angelia secrets rotate` has re-encrypted the
restored rows ([Rotating the key](../configuration.md#rotating-the-key)).

### Revoked tokens and sessions come back

A restore brings the database back as it was when the snapshot was taken. **API tokens and Admin UI
sessions revoked since then are active again**, including one you revoked because it leaked. After a
successful restore, `angelia restore` prints how many active API tokens and UI sessions the restored
database holds, with this warning. Expired sessions and sessions past `ui.session.idle_timeout` or
`ui.session.max_lifetime` are not counted.

1. Keep `angelia serve` stopped and restore with `--revoke-sessions`, which ends every UI session in the
   restored database. Users sign in again. If you already restored without it, run the same command again
   with `--force --revoke-sessions` before you start `serve`.
2. Start `angelia serve` where others can't reach it yet (for example bound to localhost) until you have
   revoked the tokens: restored tokens work as soon as it runs.
3. List the tokens with `angelia token list` (with an `admin` token) and revoke those you had revoked, or
   no longer trust, with `angelia token revoke ID|NAME`. Tokens created after the snapshot are gone:
   create them again.

`--revoke-sessions` never touches tokens: revoking them all could lock you out of the API. If no admin
token works, `angelia token create --local --scope admin --name NAME` creates one on the host.

### Systemd host, with cron

```
# /etc/cron.d/angelia-backup: every night at 03:15, keep 14 days.
15 3 * * * angelia angelia backup --config /etc/angelia/angelia.yaml --out /var/backups/angelia/angelia-$(date +\%F).db && find /var/backups/angelia -name 'angelia-*.db' -mtime +14 -delete
```

The directory must exist and be writable by the service user. The snapshots are `0600` and owned by
the user in the cron line (`angelia`): copy them off the host as that user or root. Keep the key file
elsewhere.

To restore:

```
sudo systemctl stop angelia
sudo -u angelia angelia restore --config /etc/angelia/angelia.yaml --from /var/backups/angelia/angelia-2026-12-19.db --force --revoke-sessions
sudo systemctl start angelia
```

### Docker Compose

The image has no shell, so schedule the backup from the host. With [deploy/compose/sqlite](../../deploy/compose/sqlite/compose.yaml)
(database `/var/lib/angelia/angelia.db` on the `angelia-data` volume), write a dated snapshot into the
volume (the host shell expands `$(date …)`), then copy it out:

```
day=$(date +%F)
docker compose exec angelia /usr/local/bin/angelia backup --config /etc/angelia/angelia.yaml --out /var/lib/angelia/backup-$day.db
docker compose cp angelia:/var/lib/angelia/backup-$day.db ./angelia-$day.db
```

`--out` refuses an existing file, hence the dated name. The image has no `rm`: prune old snapshots in
the volume from a one-shot container, such as
`docker compose run --rm --no-deps volume-init sh -c 'rm -f /var/lib/angelia/backup-*.db'` once they are copied.

To restore, copy the snapshot into the volume while the server still runs, give the volume back to
the image user (`volume-init` chowns `/var/lib/angelia` to 65532, so the copied file is readable),
then stop the server and run the command in a one-off container on the same volume:

```
docker compose cp ./angelia-2026-12-19.db angelia:/var/lib/angelia/restore.db
docker compose run --rm --no-deps volume-init
docker compose stop angelia
docker compose run --rm --no-deps angelia restore --config /etc/angelia/angelia.yaml --from /var/lib/angelia/restore.db --force --revoke-sessions
docker compose start angelia
```

## Postgres

`angelia backup` and `angelia restore` do not support Postgres: they exit with an error that points
here. Use the Postgres tools, which take a consistent snapshot while the server runs:

```
pg_dump --format=custom --file=angelia-$(date +%F).dump "$DATABASE_URL"

# Restore: stop every angelia process first, then into an empty database (or with --clean).
pg_restore --clean --if-exists --no-owner --dbname="$DATABASE_URL" angelia-2026-12-19.dump
```

`$DATABASE_URL` is the `database.dsn` of the instance (`postgres://…`). With a schema set through
`search_path` in the DSN, pass `--schema=NAME` to `pg_dump`. A restored dump with an older schema
version is migrated by the next `serve`, as on SQLite. The secrets key caveat above applies the same way.
