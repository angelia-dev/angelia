# The `angelia` command-line client

`angelia watch|sink|sub|secret|event|delivery|apply|token|mcp` talk to a running instance through the
[REST API](../api/README.md). The client is generated from the vendored OpenAPI
document (`internal/apiclient`, `go generate ./...`).

```
angelia watch list [--source pypi] [--label team=platform] [--limit N] [--cursor C | --all]
angelia watch get NAME
angelia watch put NAME -f watch.yaml [--dry-run]
angelia watch delete NAME [--dry-run]
angelia watch versions NAME [--prerelease=true|false] [--yanked=true|false]

angelia sink list|get|put|delete        angelia sub list|get|put|delete
angelia event list [--after SEQ] [--watch W] [--type T] [--source S] [--all]
angelia event get ID
angelia event stream [--after SEQ] [--watch W] [--type T] [--source S] [--no-reconnect]
angelia delivery list [--status dead] [--subscription S] [--event ID]
angelia delivery get ID
angelia apply -f FILE|DIR|- [--dry-run] [--prune -l key=value]
angelia import FILE... --project NAME [--dev FILE] [-l key=value] [--source KIND=NAME]
angelia mcp [--server URL] [--insecure-http]
```

`put` reads a JSON or YAML file (`-f -` for stdin) holding the body of the
matching `PUT` operation. It is idempotent: the change the server made
(`created`, `updated`, `unchanged`) is printed on stderr.

## Apply

`angelia apply` is config as code: it makes the instance match watch files.

```
angelia apply -f watches.yaml --dry-run                 # show the plan, write nothing
angelia apply -f watches.yaml                           # create and update
angelia apply -f config/ --prune -l team=platform       # also delete what left the files
```

- **Format.** Apply reads the [watch file](watch-file.md) format of
  `angelia serve --watches` unchanged: `version: 1` and the lists `sinks`,
  `watches`, `subscriptions`. The format is not deprecated and prints no
  warning, and apply needs no new key (no `kind:`). A file that `serve
  --watches` accepts is also accepted by apply. The reverse is not always
  true: a subscription in an applied file may name a sink that is on the
  server or in another file, which a `--watches` file does not allow. Each file holds exactly one YAML document, as
  the watch file requires. To split a configuration, use several files: `-f`
  takes a file, a directory (its `.yaml`, `.yml` and `.json` files, sorted, not
  recursive) or `-` for stdin (one document), and may be repeated. Names must
  be unique per kind across all files. Apply checks the structure, names and
  label types before it sends any request; the server then validates each
  object.
- **Order.** One `PUT` per object: every sink, then every watch, then every
  subscription, each in file order. `--prune` deletes afterwards, in reverse
  order: subscriptions, then watches, then sinks. The
  sequence is not atomic: a failure stops the run, and the objects before it
  stay applied. A run that failed does not prune. Run apply again after a fix to
  continue. The error names the object and the server's reason.
- **Idempotent.** `PUT` replaces the whole object, and the server answers
  `unchanged` when nothing differs, so applying the same files twice changes
  nothing.
- **Report.** Each object gets one line,
  `kind/name created|updated|unchanged|deleted|gone|kept|skipped|failed`, and a
  count line ends the report. An `updated` line is followed by the changed
  fields, as dotted paths with the old and new value
  (`interval: "1h" -> "30m"`). They are compared on what the API returns, with
  every default filled in. `-o json` prints the same report as
  `{"dry_run", "changes": [{"kind", "name", "change", "diff", "note", "error"}]}`.
- **`--dry-run`** sends every `PUT` with `?dry_run=true`. The server validates
  each object and says what it would do, and nothing is written. A dry run
  reports every failure instead of stopping at the first. It has two limits:
  - A subscription on a sink that the same run would create is reported
    without server validation, because the sink does not exist yet. Its line
    says so.
  - Deletions are computed from the lists, without a request.
- **Labels.** The `labels` of watches, sinks and subscriptions (owner labels) come from the file;
  `watch list --label k=v` finds watches, and `GET /v1/sinks?label=k=v` and
  `GET /v1/subscriptions?label=k=v` find the others.

### Prune scope

`--prune` needs a label scope, `-l key=value` (repeatable; every pair must
match). A sink, watch or subscription is deleted when it is managed by the API
(`managed_by: api`), carries every pair of the scope in its owner `labels`, and
is not in the files. Objects loaded by `angelia serve --watches`
(`managed_by: file`) are never touched. Sinks and subscriptions carry owner
`labels` since spec 0.18.0 ([watch-file.md](watch-file.md#24-sinks)); one
without them is never in a scope.

A subscription's `filter.labels` say which events it wants, not who owns it, so
they never put a subscription in the scope: another team's subscription can
listen to your watches. Apply reports the likely leftovers as `kept`, each
with the command that deletes it:

- each API subscription not in the files, without owner labels, whose
  `filter.labels` carry the scope (add the scope's labels to it, or delete it);
- each API sink in the scope and not in the files that a subscription still
  uses after the run (deleting it would fail with `sink-in-use`); the line
  names the subscriptions;
- each API sink out of the scope, not in the files, that no subscription uses
  after the run, but that an API subscription in the scope used before it.
  Idle sinks of other teams are not listed.

Delete them with `angelia sub delete NAME` and `angelia sink delete NAME` if
they are yours.

Safety rules:

- A real `--prune` run is refused, before any `PUT`, when it would delete
  objects of a kind (sinks, watches or subscriptions) and the files hold no
  object of that kind in the scope. Without this rule, an empty file, a wrong
  `-f` or `-l`, or a file that labels only its sinks would delete every
  object of that kind in the scope. `--prune-allow-empty` overrides the
  check. A dry run only warns.
- Apply warns on stderr about an object in the files that lacks the scope's
  labels: it is applied, but a prune with that scope would never delete it.
  Sinks and subscriptions without any labels get one line per kind, which
  asks to add the scope's `labels:` to let `--prune` manage them.
- Apply reads the lists once, before the `PUT`s. Right before deleting an
  object, it reads it again and keeps it (`kept`) if it is no longer managed by
  the API or left the scope. A short window between that read and the
  `DELETE` remains. Do not run two applies with overlapping scopes at the same
  time.
- An object someone else deleted first is reported as `gone`, counted apart
  from `deleted`. On any other failure the prune stops: the failed object is
  `failed`, the rest are `skipped`, the `kept` lines are still printed, and
  the error lists every object that was not deleted.

Sinks need a token with the `admin` scope, and a sink's `secret_env` must be
listed in the instance's `api.allowed_env`. Watches and subscriptions need
`write`, except a watch of `http-json` or `http-regex`: creating one, or
changing its `source` or `coordinates`, needs `admin`, because these sources
fetch a URL the watch chooses ([generic-sources.md](generic-sources.md)). A
file with such watches is therefore applied with an admin token. An example is [examples/apply.yaml](../examples/apply.yaml).

### Moving from `serve --watches` to `apply`

A name is unique per kind across owners, and the API refuses to change
file-managed objects. So `apply` on objects that `serve --watches` still loads
fails with `409 managed-by-file`, or `name taken` at the next startup.

**Preferred: adopt them in place.** An admin hands the objects over with
`POST /v1/adoptions` (the admin UI's Configure page has a "Move them to the
UI" button that does it for every file object). Ids, known versions, baselines,
holds and pending deliveries are kept ([ADR 0035](adr/0035-adopt-watch-file-resources.md)).
Then remove the objects from the `--watches` file (or drop `--watches`). Until
you do, the startup apply skips them with a warning. After that, `angelia
apply` manages them like any API object.

**Without adoption** (instances older than spec 0.10.0), move objects to the API
by recreating them:

1. Remove them from the `--watches` file (or drop `--watches`) and restart
   `angelia serve`. The startup apply deletes the file-managed rows:
   - pending deliveries of the removed subscriptions become `dead` with
     `subscription removed`;
   - a watch's target and its known versions are deleted when no other watch
     uses the target;
   - releases a removed watch held in cooldown are deleted with it (the
     `pending_release` rows cascade) and are never emitted: the new watch does
     not inherit them, and its baseline records those versions as known;
   - events and deliveries already recorded stay as history.
2. Run `angelia apply` with the same objects right away. They are created anew,
   with new ids. Events of a new watch carry the new id in `data.watch.id`.
   Subscriptions start with no deliveries.

**Version baseline.** A new watch starts with `baseline_done` false, and a
watch's first check is always a baseline ([policy.md](policy.md)): the versions
known at that check are recorded without events, whatever the state of the
target. So a version found between the restart and the new watch's first check
emits no event for the new watch. This holds in both cases: when the old target
was deleted in step 1, and when another watch kept it (the other watch's checks
may find the version, but only that watch emits for it). Keep the gap between
the restart and the apply short.

## Import

`angelia import` reads dependency manifests and prints a [watch file](watch-file.md) with one watch
per registry dependency. It makes no network request, needs no server and reads no client
configuration. You apply its output with the config-as-code path above:

```
angelia import requirements.txt --dev requirements-dev.txt --project api \
  | angelia apply -f - --prune -l project=api
```

Running it again on the same manifests prints the same bytes. Piped into `apply --prune` with the same
label scope, it creates watches for new dependencies, leaves the others `unchanged` and deletes the
watches of dependencies the manifests dropped. Angelia does not compare a pin with the registry and
does not open pull requests (that stays Renovate's job): the import tells Angelia what to watch, and
events then tell your pipeline that something shipped. See [examples/import](../examples/import).

```
angelia import FILE... --project NAME [--dev FILE]... [-l key=value]...
               [--include runtime,dev,optional,peer] [--exclude GLOB]...
               [--source KIND=NAME | --source @scope=NAME]... [--interval DURATION]
               [--policy FILE] [--subscribe SINK]
               [--format auto|requirements|package-json] [--strict] [-v]
```

- **Formats.** `requirements*.txt` and `*.requirements.txt`, and `package.json` (the format is chosen
  from the file name, or forced with `--format requirements|package-json`). Several files of one or
  more formats make one watch file, watches sorted by name. `--dev FILE` is a requirements file
  whose entries are `dev` dependencies. Not yet supported: `pyproject.toml`, `Cargo.toml`, `go.mod`,
  `Dockerfile`.
- **Output.** Stdout is the watch file; its first line is a comment naming the input files (no time,
  no path outside the arguments). Stderr gets warnings and, with `-v`, one line per dependency
  (`requests 2.31.0 -> api-pypi-requests`). Exit status 0 on success, non-zero when a manifest cannot
  be read or `--strict` finds a skipped line.
- **Names.** `<project>-<kind>-<package>`, for example `api-pypi-requests`. `--project` is required and
  matches `^[a-z0-9][a-z0-9-]{0,23}$`. `kind` is the source kind (`pypi`), never the instance name, so
  moving a dependency to a mirror keeps the watch. The package is the canonical name (PEP 503 for PyPI)
  with every character outside `[a-z0-9._-]` replaced by `-`. A name over 63 characters is cut to 54 and
  gets `-` and the first 8 hex digits of the SHA-256 of kind, a NUL byte and the canonical name. Two
  dependencies that map to one name are an error naming both.
- **Labels.** The owner labels are the `-l key=value` pairs, the same ones you pass to `apply --prune -l`;
  without `-l` the owner label is `project=<project>`. Each watch also gets `dependency: runtime`,
  `dev`, `optional` or `peer` (a package declared with several types gets the first of that
  order), so a subscription can route only runtime dependencies. They show up in every event as
  `data.watch.labels`. `dependency` is reserved. Label rules are the watch file's.
- **Types.** `--include` keeps the listed types and drops the rest; the default is every type but `peer`
  (`--include runtime,optional,dev,peer` adds it). A requirements file is `runtime`, or `dev` when
  passed with `--dev`; `package.json` maps `dependencies` to `runtime`, `optionalDependencies` to
  `optional`, `devDependencies` to `dev` and `peerDependencies` to `peer`.
- **Pins and ranges** (`requests==2.31.0`, `django>=4.2`) are ignored: every watch keeps the default
  `baseline: true`, so versions known at its first check are recorded without events and later
  releases are reported. Pins show in `-v` only.
- **`--exclude GLOB`** leaves out packages whose name (as written or canonical) matches the glob
  (`path.Match` syntax, repeatable).
- **`--interval`** sets `interval` on every watch; `--policy FILE` copies the policy block in the file
  (the keys of a watch's [`policy`](watch-file.md), for example `cooldown: 48h`) into every watch,
  validated like a watch's and reported with the line in the file. The scheme is never set: it is the
  kind's default.
- **`--source KIND=NAME`** (`--source pypi=pypi-internal`, `--source npm=npm-mirror`) sets `source: NAME`
  on every watch of the kind, where NAME is a named instance of the
  [instance configuration](private-registries.md). For npm, `--source @acme=npm-internal` maps one
  scope and wins over `npm=...`; a scope needs its `@`. The watch name keeps the kind (`api-npm-...`).
  The import never reads `--index-url` lines, `.npmrc` or `.pypirc`; the server validates the name at
  `apply`.
- **`--subscribe SINK`** adds one subscription `<project>-deps` on an existing sink, with its owner
  `labels` and its `filter.labels` both equal to the owner labels, so `apply --prune` with the same
  scope deletes it once it leaves the file. The sink is not in the output and is never pruned by it.

What `requirements.txt` supports (a documented subset of pip's grammar, no network, no `pip`):

- Comments (`#` at the start of a line or after whitespace), `\` line continuations and blank lines.
  PEP 508 requirements `name[extras] specifier ; marker`: extras, specifiers and markers are parsed and
  ignored (a dependency for one platform is still a dependency).
- `-r FILE` / `--requirement FILE`, relative to the including file, nested at most 8 deep; a cycle
  is an error naming the files. `-r https://...` is an error.
- Skipped with one warning each (file, line, reason): `-c` / `--constraint`, `-e` / `--editable`, local
  paths, VCS and URL requirements (`git+...`, `name @ https://...`), lines with `${VAR}` in the name
  and unknown options. `--strict` turns each into an error, which is useful in CI.
- Ignored with one warning per file: `-i`, `--index-url`, `--extra-index-url`, `-f`, `--find-links`,
  `--trusted-host` (use `--source`). Ignored silently: `--hash`, `--pre`, `--no-binary`,
  `--only-binary`, `--prefer-binary`.

What `package.json` supports (read with `encoding/json`; an invalid file is an error with its line):

- The keys `dependencies`, `optionalDependencies`, `devDependencies` and `peerDependencies` (peer only
  with `--include`). `bundledDependencies`, `overrides` and `resolutions` are ignored, lockfiles are
  out of scope. A missing key is fine; a key that is not an object, or a version that is not a string,
  is skipped with a warning.
- `npm:real-name@range` aliases import `real-name`. Skipped with one warning each: `file:`, `link:`,
  `portal:`, `workspace:`, `git...:`, `github:` and `user/repo` shorthands, and `http(s):` tarballs.
- A scoped name such as `@types/node` makes the watch name `api-npm-types-node`. A package in several
  keys is imported once, with the first type of runtime, optional, dev, peer. Two different names that
  make one watch name (`@a/b-c` and `@a-b/c`) are an error naming both: leave one out with `--exclude`.

Watch what happens next:

- **`PUT` replaces the whole object.** Whatever you tuned by hand or in the [admin UI](admin-ui.md) on an
  imported watch (interval, labels, policy) is put back by the next `import | apply`. Leave such a
  watch out of the import with `--exclude` and manage it separately.
- **The admin UI** edits the rows `apply` creates, since they are API-managed. If you load the output
  with `serve --watches` instead, the rows are file-managed and the UI shows them read-only until
  they are [adopted](adr/0035-adopt-watch-file-resources.md); the startup apply then skips adopted
  names with a warning. The recommended path is `apply`.
- Changing the name of a dependency's watch (a new `--project`) is a delete and a create: the new
  watch starts a new baseline.

## Connection

Each value comes from the first source that sets it:

| | server | token |
|---|---|---|
| 1. flag | `--server URL` | `--token TOKEN` (visible in process lists; prefer 2 or 3) |
| 2. environment | `ANGELIA_SERVER` | `ANGELIA_TOKEN` |
| 3. client config file | `server:` | `token:` |
| 4. default | `http://localhost:8080` | none |

The client config file is `$XDG_CONFIG_HOME/angelia/config.yaml`, or
`~/.config/angelia/config.yaml`:

```yaml
server: https://angelia.example.com
token: <api token>
```

It is not the instance configuration of `angelia serve` (`--config`). A file
that holds a `token` must not be readable by group or others (`chmod 600`);
otherwise the command fails (the idea of ssh's private key check, but weaker:
only the mode of the file is checked, not its owner or its directory). The
check runs even when a flag or variable supplies the token. The token is never
printed, not even in errors, and an invalid server URL is never echoed.

### Plain http

The token is sent as a bearer header, so with `http://` it travels in clear
text. The client refuses to send a token over `http://` to a host that is not
loopback (`localhost`, `127.0.0.0/8`, `::1`) and names `--insecure-http`, which
allows it for one command. Use an `https://` server URL instead.

## MCP server

`angelia mcp` serves the MCP tools (`list_watches`, `latest_version`, `events_since`, `add_watch`,
`ack_event`) on stdin and stdout, for an agent host that starts it. Each tool call is a REST call with the
connection above (the same flags, variables, client config file, `chmod 600` check and `--insecure-http`
rule); it never opens the database. stdout carries only MCP messages and logs go to stderr; the command
ends when the host closes stdin. A tool call still in flight then is abandoned: its result is never sent,
and a REST write it already made (`add_watch`, `ack_event`) may or may not have happened. Tools, scopes, errors and a host configuration: [mcp.md](mcp.md).

## Event stream

`event stream` reconnects without limit after a connection error, a clean end
of stream, 5xx and 429 answers (honouring `Retry-After`), resuming after the
last event seen, and prints one `reconnecting in ...` line on stderr each time.
The wait is the server's `retry:` hint, clamped to 100 ms-5 min. A connection
silent for 45 s (three keep-alives) is dropped and reopened. Other 4xx answers
(401, 403, 410) end the command, and so does `429 too-many-failed-auth`, which
the server sends instead of a `401` after too many failures. Ctrl-C stops it. `--no-reconnect` exits when
the stream ends.

`--all` of `event list` and the other lists stops with an error when the server
repeats a cursor or `next_after` does not grow.

## Dead letters and replay

```
angelia deliveries list --status dead [--subscription S] [--event ID] [--all]
angelia replay --delivery ID
angelia replay --event ID [--status dead,delivered] [--dry-run]
angelia replay --subscription NAME --since T [--until T] [--status dead,delivered] [--dry-run]
```

A delivery that used up its retries is `dead`; `deliveries list --status dead`
is the dead-letter view. `replay` queues deliveries again
(`POST /v1/deliveries/{id}/replay` for `--delivery`, `POST /v1/replays`
otherwise). A replay queues the **existing** delivery again, due now: same id,
same idempotency key, `attempts` keeps counting and the retry budget starts
again from the replay (spec decision 28). A receiver that deduplicates on the
idempotency key may drop a replayed delivery it already accepted.

- `--event` replays the deliveries of one event; `--subscription` with
  `--since` replays those of one subscription whose event `time` is in
  `[since, until)`. The two can be combined.
- Only `dead` deliveries are replayed unless `--status` adds `delivered`.
  `pending` and `in_flight` deliveries, and those whose subscription or sink is
  gone, are skipped; `--delivery` on one of them fails with
  `409 not-replayable`.
- `--since` and `--until` take an RFC 3339 time, `now`, or a duration back from
  now (`24h`, `90m`, `7d`). `--until` defaults to now. Times are sent in UTC,
  cut to milliseconds.
- `--dry-run` shows what would be replayed and queues nothing. The API has no
  dry run for a single delivery, so `--delivery` refuses it (and the other
  selectors).

The output says how many deliveries were queued again and lists them (the
server lists at most 100; the summary line says when the list is cut). With
`-o json` it is the API's `ReplayResult` (`replayed`, `dry_run`, `deliveries`,
`truncated`); `--delivery` prints its one delivery in the same shape.

Replay needs a token with the `write` scope. The server writes one audit
record per replay that ran (not for a dry run or a refused request): `"audit":
true`, `"action": "replay"`, the `principal` (token id) and `request_id`, the
selector as given (`delivery`, or `event`, `subscription`, `since`, `until`
and `status`, plus the resolved `subscription_id`), the count `deliveries`,
the first 100 `ids` (`[]` when nothing matched) and `from_status`, the number
of replayed deliveries per state they were in before (`{"dead": 2,
"delivered": 1}`), which tells a resend of a `delivered` delivery apart.

## Stored secrets

```
angelia secret set NAME --from-file PATH|- [--host HOST[:PORT]]... [--dry-run]
angelia secret list [--all]
angelia secret get NAME
angelia secret delete NAME [--dry-run]

angelia secrets keygen [--out FILE]
angelia secrets rotate [--dry-run] [--batch N] [--config FILE]
angelia secrets status [--config FILE]
```

`angelia secret` manages the instance's [stored secrets](configuration.md#stored-secrets)
through the API (`/v1/secrets`, `admin` scope). A sink names one with a `*_ref`
key, such as the webhook's `secret_ref: ci-webhook`; the dispatcher role reads
it from the store at each delivery. See [Stored secrets](configuration.md#stored-secrets).

- The value is read from `--from-file` (a path, or `-` for stdin), never from
  an argument, so it stays out of the shell history and the process list.
- Exactly one trailing newline (`\n` or `\r\n`) is stripped, because editors
  end files with one. Anything else, including other whitespace, is stored as
  is. The value is at most 64 KiB, and any bytes are allowed (it is sent as
  `value_base64`).
- `--host` binds the secret to the hosts it may be sent to (`host` or
  `host:port`, exact match, repeatable): a sink whose URL is on another host
  fails each delivery before sending, and it is retried. Without it the
  secret may be sent to any host its sink names.
- Values are **write-only**: `list`, `get` and `set` print the name, hosts,
  key id, the sinks that reference the secret and the times, never the value.
- `delete` of a secret that a sink references fails with `409 secret-in-use`,
  naming the sink.
- With no key configured on the instance, `set` fails with
  `422 secrets-key-missing`.
- Writing a sink, watch or subscription that adds, changes or removes a
  `*_ref` key needs the `admin` scope, even where the object needs only
  `write`.

`angelia secrets` runs on the instance: it reads the same configuration as
`serve` and opens the database directly. `keygen` prints a new key, or writes
it to a new file (mode `0600`, never overwriting one). `rotate` re-encrypts
every stored secret under the primary key and `status` counts the stored
secrets per key, read-only; see [Rotating the key](configuration.md#rotating-the-key).
Neither prints a value, and neither creates a database: a `database.dsn` that
names no file is an error.

## API tokens

```
angelia token generate [--out FILE]
angelia token create --local --name NAME [--scope read|write|admin] [--expires-in D | --expires-at T] [--config FILE]

angelia token create --name NAME [--scope read|write|admin] [--expires-in D | --expires-at T] [-o json]
angelia token list [--include-revoked] [--limit N] [--cursor C | --all] [-o json]
angelia token revoke ID|NAME [--yes]
```

`generate` and `create --local` run on the instance and need no API token (ADR 0030 T7). `create`,
`list` and `revoke` without `--local` go through the API (`/v1/tokens`) with an `admin` token, found
as for the other commands ([connection](#connection): `--server`, `--token`, `ANGELIA_SERVER`,
`ANGELIA_TOKEN`, the client config file).

- `generate` prints a new token and a newline, for
  [`api.bootstrap_token_file`](configuration.md#api-tokens). Nothing is stored. With `--out` the token is
  written to a new file with mode `0600` (an existing file is never overwritten) and only its id is
  printed, on stderr. The file is an admin credential once the instance has stored it.
- `create --local` creates a token in the instance's database directly. It reads `database.dsn` from the
  instance configuration (`--config` or `ANGELIA_CONFIG`), loads no secrets key, and never creates or
  migrates the database: a database that does not exist, or whose schema is older than migration 00021,
  is an error. It is how the first admin token is made, and the recovery path when none is left. The
  creator is recorded as `local`.
  - The token is printed **alone on stdout**, one line, so `TOKEN=$(angelia token create --local …)`
    works. Its id, name, scope and expiry, and "shown once", go to stderr. The token is never printed
    again: store it now.
  - `--name` is required and matches `^[a-z0-9][a-z0-9._-]{0,62}$`; it must be unique among active
    tokens. `--scope` defaults to `admin`.
  - `--expires-at` takes an RFC 3339 time and `--expires-in` a duration from now (`90d`, `720h`); either
    must be in the future, and at most one is given. Without them the token never expires.
  - `--config` applies only with `--local` (without it the command talks to the API) and is refused otherwise.
  - `--local` cannot be combined with `--server`, `--token` or `--insecure-http`: it never talks to the
    API, so they would be ignored (a usage error). `-o` does not apply to it either.
- `create` (through the API) prints the token alone on stdout and the id, name, scope and expiry on
  stderr, exactly like `--local`. `--scope` defaults to `read` there (least privilege; `--local` defaults
  to `admin`). With `-o json` it prints the `201` body instead, **which contains the token**: it is as
  sensitive as the token, so do not pipe it into a log or a CI artefact. The creator is the calling
  token's id. A name that an active token already has is a `422`.
- `list` shows the id, name, scope, creation, expiry and last use of each token (never a token or a
  hash); `--include-revoked` adds revoked tokens and a `REVOKED` column. Expired tokens are always listed.
- `revoke` takes a token's id or the name of an active token (resolved through `list`). Pass the id, never
  the token: a token given by mistake is refused and not echoed. Revoking a revoked token changes nothing.
  Revoking the **last active admin token** (counting only admin tokens that are not revoked or expired) is
  refused unless `--yes` is given, since without an admin token the API cannot manage tokens; recover
  with `angelia token create --local`. There is no interactive prompt.
  The token stops working from the next request, and an open event stream notices within a minute.
- A token is never written to a log or an error message by these commands. `--token` on the command
  line is visible in process lists; prefer `ANGELIA_TOKEN` or the client config file.

## Backup and restore

```
angelia backup  --out FILE            [--config FILE]
angelia restore --from FILE [--force] [--revoke-sessions] [--config FILE]
```

Instance-side, like `token create --local`: both read `database.dsn` from the instance configuration and
do not use the API. `backup` writes a checked SQLite snapshot while `serve` runs; `restore` is offline
(stop `serve` first) and replaces the database only with `--force`. On Postgres both point to
`pg_dump`/`pg_restore`. The secrets key is not in the database: back it up separately.

A restore brings back API tokens and UI sessions revoked since the snapshot. `restore` prints how many
are active and warns about it; `--revoke-sessions` ends every UI session. Tokens are left alone: check
them with `angelia token list` and revoke them with `angelia token revoke ID|NAME`. See
[Backup and restore](operations/backup.md#revoked-tokens-and-sessions-come-back).

## Output

`-o table` (default) prints aligned columns for a list and a `FIELD VALUE`
table for one resource. `-o json` prints the API's JSON: for a list the page
(`items`, `next_cursor`; for events `items`, `next_after`, `has_more`), and for
`event stream` one record per line. Tables go to stdout; hints (the cursor of
the next page, the change a `put` made) go to stderr.

## Webhook secrets

```
angelia webhook secret new
```

prints a new Standard Webhooks signing secret, `whsec_` plus the base64 of 32 bytes from the system's
secure random source. It runs locally, needs no instance and stores nothing. See
[webhooks.md](webhooks.md) for where to put it and how to rotate it.

## Shell completion

```
source <(angelia completion bash)     # also zsh, fish, powershell
```
