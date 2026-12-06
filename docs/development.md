# Developing psync

Conventions for working on psync. Extend this file when a change sets a new
one.

## Checks

```
go vet ./...          # also the compile check; never build binaries into the tree
go test ./...
golangci-lint run
```

`CGO_ENABLED=0 go build -o /dev/null ./cmd/psync` must keep working: the
daemon and CLI are pure Go. Only `cmd/psync-app` (the desktop app) may use
cgo, and nothing under `cmd/psync` may import it or its GUI dependencies.

Two tests are opt-in, because they touch the machine rather than temporary
directories:

- `PSYNC_TEST_JOURNAL=1 go test ./internal/logging` writes an entry to the
  real journald and reads it back with `journalctl`.
- `PSYNC_TEST_SYSTEMD=1 go test ./cmd/psync` builds the binary, installs a
  uniquely named copy of the shipped user unit in
  `$XDG_RUNTIME_DIR/systemd/user`, and checks that the daemon starts under
  it, creates its database, logs natively to the journal, and is refused,
  without a restart loop, on a newer schema. It removes the unit afterwards.

## Layout

- `cmd/psync`: `main` only; it calls `internal/cli`.
- `cmd/psync-app`: the desktop app, when it arrives.
- `internal/cli`: the command tree (urfave/cli v3). One function per
  command, returning `*cli.Command`, wired into `Command()`.
- `internal/config`: locating an instance (state, config, socket).
- `internal/daemon`: the daemon's lifecycle. Subsystems hang off `Daemon`
  and are started in `Open` and stopped in `Close`.
- `internal/db`: the SQLite database and its migrations.
- `internal/localapi`: local API service implementations and the client.
- `internal/logging`: slog setup and the journald handler.
- `internal/systemd`: the user unit and `sd_notify`.
- `internal/daemontest`: helpers for running daemons in tests.
- `internal/gen`: generated protobuf and Connect code. Never edit it.
- `proto/`: protobuf sources.

Nothing is global: no package-level state beyond constants and embedded
files, so several daemons can run in one test process.

## Configuration, flags and environment

Every flag has a `PSYNC_*` environment variable named after it
(`--state-dir` is `PSYNC_STATE_DIR`). Flags that locate an instance are
global, on the root command:

- `--state-dir`, `PSYNC_STATE_DIR`: default `$XDG_STATE_HOME/psync`, then
  `~/.local/state/psync`. Kept at `0700`; the daemon tightens a looser mode
  and logs a warning.
- `--config-dir`, `PSYNC_CONFIG_DIR`: default `os.UserConfigDir()/psync`.
  Kept at `0700`. Nothing reads it yet.
- `--socket`, `PSYNC_SOCKET`: default `$XDG_RUNTIME_DIR/psync/psync.sock`,
  then `psync.sock` in the state directory. The socket directory is kept at
  `0700` and the socket at `0600`.

Listener addresses, when they arrive, follow the same pattern and these
names, so that tests can put each instance on its own ports (`127.0.0.1:0`
works for tests that read the bound address back from the daemon):

- `--mcp-addr`, `PSYNC_MCP_ADDR`: default `127.0.0.1:8485`.
- `--peer-addr`, `PSYNC_PEER_ADDR`: default `:8486`.

Parent folders are registered in the database rather than in flags, so a
test instance gets its own folders by having its own state directory.

`config.Config` holds the resolved locations; `Resolve()` fills in
defaults and makes paths absolute. Add new locations there, not as ad hoc
`os.Getenv` calls.

The daemon holds an exclusive `flock` on `<state>/psync.lock`, so two
daemons never share a state directory. A socket that answers is refused as
in use; a socket file that doesn't answer is removed as stale.

## Logging

`log/slog` throughout. Pass a `*slog.Logger` down explicitly; never use
`slog.Default()` in daemon code.

`psync daemon --log-format` is `auto` by default: the native journald
protocol when stderr is the journal stream systemd set up (`JOURNAL_STREAM`),
text on stderr otherwise. `journal`, `text` and `json` force a format.
`--log-level` is `debug`, `info`, `warn` or `error`.

In the journal every attribute is a field: the key upper-cased, other
characters than `[A-Z0-9_]` turned into `_`, groups joined with `_`. So
`logger.Info("applied migration", "migration", id)` can be found with
`journalctl --user -u psync MIGRATION=<id>`. Use `snake_case` keys, and
`err` for errors.

## Database

modernc.org/sqlite (pure Go), opened by `db.Open` with WAL, foreign keys, a
10 s busy timeout and `BEGIN IMMEDIATE` transactions. Use `STRICT` tables.

### Migrations

Migrations are embedded SQL files in `internal/db/migrations`, named
`YYYYMMDDHHMMSS_slug.sql` with a UTC timestamp, the slug in lowercase
`[a-z0-9_]`. A misnamed `.sql` file is an error, not ignored.

The daemon runs them at startup, which the design records as a deliberate
exception to "services never migrate themselves". `db.Migrate`:

1. records applied migrations by ID in `schema_migrations`, as a set;
2. refuses the database with `db.ErrSchemaTooNew` if it holds an ID the
   binary does not embed, before changing anything. The CLI exits with
   status 3, which the unit's `RestartPreventExitStatus` treats as final;
3. takes a `VACUUM INTO` backup in `<state>/backups/` before applying
   anything to an existing database, and keeps the newest five. A freshly
   created database is not backed up;
4. applies each pending migration in its own transaction, together with its
   `schema_migrations` row, in ID order.

Because applied migrations are a set, not a version number, migrations
written on parallel branches merge without renumbering: give yours the
timestamp of when you write it, and each branch's migration is applied
wherever it is missing. A migration that sorts before one already applied
is still applied (and logged as out of order). So a migration must not
depend on another branch's unmerged migration, and must make sense applied
after any migration written at the same time. Never edit a migration once
it has been merged; add a new one.

Test upgrades with `db.OpenOptions.Migrations` or
`daemontest.WithMigrations`, passing a `fstest.MapFS`.

## Protobuf and Connect

- Sources live in `proto/`, one directory per package and version:
  `proto/psync/local/v1` for the local API, `proto/psync/peer/v1` for the
  peer API. Packages are `psync.<api>.v<N>`.
- `buf.yaml` lints with `STANDARD` and checks breaking changes with
  `WIRE_JSON`. Changes within a version stay additive, as the design's
  protocol version ranges require.
- `go generate .` (from the repository root) runs `go tool buf lint` and
  `go tool buf generate`. buf, protoc-gen-go and protoc-gen-connect-go are
  `tool` directives in `go.mod`; never install them, and never use one from
  `PATH`. Commit the generated code in `internal/gen`.
- buf is pinned at v1.74.0, because later versions require a pre-release of
  google.golang.org/protobuf, and tool dependencies share the module graph
  with the daemon. Move it forward once buf depends on a released protobuf.
- Connect code is generated with the `simple` option: handlers take and
  return plain messages (`GetInfo(ctx, *GetInfoRequest)`). Request headers
  and peer information are available through
  `connect.CallInfoForHandlerContext`.
- Every Connect handler sets `connect.WithReadMaxBytes`; Connect has no
  default limit.
- The local API (unix socket, plain HTTP/1.1) keeps to unary and
  server-streaming RPCs. Register its services on the mux in
  `daemon.listen`, and add a client to `localapi.Clients`.

## Tests with several daemons

`internal/daemontest` starts daemons inside the test process:

```go
a := daemontest.Start(t, "a")
b := daemontest.Start(t, "b")

info, err := a.Client.Daemon.GetInfo(t.Context(), &localv1.GetInfoRequest{})
```

Each instance gets its own temporary state and config directories, and a
socket in a short directory under `os.TempDir()` (socket paths are limited
to 107 bytes). Logs go to the test output, tagged with the instance name.
Instances stop when the test ends, or with `Stop()`.

- `daemontest.WithConfig(cfg)` sets locations explicitly; empty fields get
  fresh directories. Restart an instance on its old state with
  `daemontest.Start(t, "a", daemontest.WithConfig(a.Config))` after
  `a.Stop()`.
- `daemontest.Open` opens without serving, for tests that expect startup to
  fail.
- Extend `daemontest` with options as subsystems arrive (listener addresses,
  parent folders, pairing two instances), rather than repeating setup in
  each test.

## systemd

The user unit is `internal/systemd/psync.service`, a template rendered by
`psync systemd unit`. It is `Type=notify`: the daemon sends `READY=1` once
the database is migrated and the socket is listening, so
`systemctl --user start psync` returns only when the daemon is usable. See
[running.md](running.md) for installing it.

## Merging parallel branches

Work lands on `main` through `git merge --no-ff` of a `feature/` branch.
When a merge conflicts:

- `go.mod`: keep both sides' `require` and `tool` entries, then run
  `go mod tidy`. Never take one side's `go.sum` wholesale.
- Generated code in `internal/gen`: never hand-merge it. Merge the `.proto`
  sources, then run `go generate .` and commit the result.
- Migrations: they merge as a set (see [Migrations](#migrations)), so two
  branches only collide if they picked the same timestamp ID. Give the later
  one a new timestamp; never renumber a migration that is already on `main`.
- After the merge, run every check under [Checks](#checks), including the
  `CGO_ENABLED=0` build, and fix breakage in a separate commit on `main`.

## Commits

Commit messages start with a lowercase letter.
