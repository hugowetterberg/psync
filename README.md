# psync

> **psync has moved into [Ladulås](https://github.com/hugowetterberg/ladulas).**
> The daemon is `ladulas-sync`, behind `ladulasd`, which terminates the peer
> TLS and routes sync between the machines Ladulås has paired: there is no
> pairing, identity or certificate of psync's own any more, and the tier a
> machine was paired into decides whether it syncs and administers. The
> command line is `ladulas sync …` (no `psync` alias), the MCP tools are
> reached through `ladulas sync mcp`, and the desktop application is the
> Sync page of `ladulas gui`, on the one tray. The first `ladulas-sync
> migrate` on a machine imports this machine's parent folders, rules,
> opt-outs and pauses from psync's database, read in place and left there,
> and stops `psync.service`; history does not come across. Projects are
> also Ladulås's shared noun now: commit cards name them, published
> commands run in them, and agents talk in a room per project. This
> repository will be archived; new work goes to Ladulås.

psync keeps folders of projects in sync between your machines. You register
a **parent folder**, such as `~/Projects`, and every directory directly
inside it is a **project** that syncs to every paired machine that has the
same parent folder.

It differs from a general-purpose file syncer in three ways:

- **Projects rest.** A project nobody has touched for a day stops being
  watched with inotify and is scanned on a schedule instead, hourly at
  first and weekly once it is dormant, so a large tree of old projects
  costs almost nothing.
- **Git repositories sync as git.** Objects travel as packs, refs are
  merged, and each machine keeps its own index and runs its own `git gc`.
  Unpushed branches and stashes follow you between machines.
- **Agents can ask.** An MCP server lets a coding agent have its changes
  picked up at once and confirm that every online peer has them.

There are two binaries: `psync`, the daemon and command line, which is pure
Go and runs as a systemd user unit, and `psync-app`, a Fyne desktop app with
a tray icon. [docs/architecture.md](docs/architecture.md) explains how they
fit together.

## Documentation

| Document | What it settles |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | How psync is built: processes, topology, activity states, the database, the three APIs, and the package map. Start here before changing it. |
| [docs/running.md](docs/running.md) | Operating a daemon: files and directories, logs, pairing in detail, the peer listener, watch limits, upgrades and rollback. |
| [docs/security.md](docs/security.md) | Who can do what: pairing, the peer listener's authorization, remote admin, the MCP listener, and what an approved peer can do to you. |
| [docs/file-sync.md](docs/file-sync.md) | How working-tree files replicate: versions, the stream, transfer, the apply order and crash recovery, conflicts, the trash, opting out. |
| [docs/first-sync.md](docs/first-sync.md) | Pairing a folder that already exists on several machines, and moving one from Syncthing. |
| [docs/git-sync.md](docs/git-sync.md) | How repositories replicate: the split of `.git`, ref merging and conflict refs, stashes, locks. |
| [docs/rules.md](docs/rules.md) | Ignore and demotion rules, large-file approvals, their replication and history. |
| [docs/status.md](docs/status.md) | `psync status`, `psync history`, and the folder and project commands. |
| [docs/mcp.md](docs/mcp.md) | The MCP server and its tools, including the in-sync check. |
| [docs/remote-admin.md](docs/remote-admin.md) | Administering a headless machine from another one, and the audit log. |
| [docs/desktop-app.md](docs/desktop-app.md) | The tray and the window of `psync-app`. |
| [docs/development.md](docs/development.md) | Conventions for working on the code: checks, layout, tests with several daemons. |

## Requirements

| Requirement | Needed for | Without it |
| --- | --- | --- |
| Linux | everything | psync does not build for other systems; see [Limitations](#limitations) |
| Go 1.27.4 or later | building from source | — |
| `git` on `PATH` (or `psync daemon --git`) | syncing repositories as git | the daemon logs that git-aware sync is off and syncs files only: a repository's config and hooks travel, its objects and refs do not |
| a systemd user manager | running the daemon as a unit | run `psync daemon` some other way; it logs to stderr |
| a C compiler and the GL, X11 and Wayland headers | building `psync-app` only | the daemon and CLI need none of it |

## Quick install

From a checkout, `scripts/linux-install.sh` does everything below: it
builds `psync` and `psync-app`, writes and enables the user unit, and
(re)starts the daemon and the app. Run it again after pulling to upgrade.
`--no-app` skips the desktop app and `--linger` enables lingering for a
headless machine. It needs no root and leaves the firewall alone.

The rest of this section and the next do the same by hand.

## Installing the daemon

From a checkout:

```
CGO_ENABLED=0 go install ./cmd/psync
```

This puts a static binary in `$(go env GOPATH)/bin` (or `$GOBIN`), which
has to be on your `PATH`. `psync --help` lists the commands.

### The systemd user unit

```
mkdir -p ~/.config/systemd/user
psync systemd unit > ~/.config/systemd/user/psync.service
systemctl --user daemon-reload
systemctl --user enable --now psync
```

`psync systemd unit` writes the path of the binary that ran it into
`ExecStart`, so run the installed binary, not `go run`; `--exec` names
another path. The unit is `Type=notify`, so `enable --now` returns once the
database is migrated and the daemon is listening. Check it with
`psync info`, and read its log with `journalctl --user -u psync -f`.

**On a headless machine, enable lingering**, or the unit runs only while
you are logged in:

```
loginctl enable-linger
```

It needs no root for your own user. [docs/running.md](docs/running.md)
covers the state and socket locations, logs, and upgrades.

## Installing the desktop app

`psync-app` is built with cgo against GL, X11 and Wayland. Install the
build dependencies first.

Arch:

```
sudo pacman -S --needed base-devel mesa libx11 libxcursor libxrandr libxinerama libxi libxxf86vm wayland libxkbcommon
```

Debian and Ubuntu:

```
sudo apt install gcc pkg-config libgl1-mesa-dev xorg-dev libwayland-dev libxkbcommon-dev
```

Then:

```
go install ./cmd/psync-app
psync-app
```

The first build compiles Fyne's GL driver and takes a few minutes. The app
talks only to the daemon on its unix socket, and keeps working (grey icon)
while the daemon is down. Nothing starts it automatically; add it to your
desktop's autostart if you want it at login.

**The tray icon needs a StatusNotifierItem host.** KDE and most other
desktops have one; stock GNOME does not, and needs the
[AppIndicator and KStatusNotifierItem Support](https://extensions.gnome.org/extension/615/appindicator-support/)
extension. Without a tray the window still works. See
[docs/desktop-app.md](docs/desktop-app.md).

## Pairing a first peer

Run the daemon on both machines, A and B. Pairing is mutual and has to be
confirmed on a terminal on each side, so an agent's shell cannot do it.

1. On B, note its fingerprint: `psync info`.
2. On A, add B by any address that reaches it: LAN IP, Tailscale IP or
   MagicDNS name, with an optional `:port`. Passing the fingerprint has it
   checked for you:

   ```
   psync peer add --id <B's fingerprint> 192.168.1.20 b.tailnet.ts.net
   ```

3. On B, accept the request:

   ```
   psync peer list
   psync peer accept <A's ID prefix>
   ```

   Both machines now list each other as `paired`.

4. Share a parent folder. On A:

   ```
   psync folder add ~/Projects
   ```

   It prints a folder ID and the command to run on B:

   ```
   psync folder join <folder ID> ~/Projects
   ```

If the folder already exists on both machines, for example because
Syncthing kept it in sync, read [docs/first-sync.md](docs/first-sync.md)
first: Syncthing has to let go of it, and files you deleted while the two
were apart come back. `psync status` shows peers, projects and whether each
peer is in sync.

## Network

| Listener | Address | Reachable from |
| --- | --- | --- |
| peer API (HTTP/2, mutual TLS 1.3) | `:8486/tcp`, every interface | other machines |
| MCP (plain HTTP) | `127.0.0.1:8485` | this machine only |
| local API (CLI, desktop app) | `$XDG_RUNTIME_DIR/psync/psync.sock` | your user only |

Peers need to reach each other on **TCP 8486**. If the machine runs a host
firewall, open it, for example `sudo ufw allow 8486/tcp`, or only on the
tailnet with `sudo ufw allow in on tailscale0 to any port 8486 proto tcp`.
On Tailscale, a tailnet policy that restricts traffic has to allow
`tcp:8486` between your machines. The listener binds every interface, so a
Tailscale address that appears after the daemon started works without a
restart. Port 8485 is loopback-only and must not be opened.

`psync daemon --peer-addr` and `--mcp-addr` move the listeners. Addresses
announced to peers, and the name they see, are in
[docs/running.md](docs/running.md#the-peer-listener).

## Connecting Claude Code

```
claude mcp add --scope user --transport http psync http://127.0.0.1:8485/mcp
```

There is no token or certificate. When an agent has finished changing a
project, it calls `sync_status` with its working directory; psync scans
the project and reports whether every online peer has the changes. The
server's instructions tell the agent so. [docs/mcp.md](docs/mcp.md) lists
every tool.

## Limitations

- **Linux only.** psync does not compile for macOS: file operations rely on
  `renameat2` and `syncfs(2)`, logging on journald's memfd protocol, and
  there is no FSEvents watcher.
- **Power loss is tested by simulation.** The crash tests stop the daemon
  between the steps of an apply and damage the tree the way a power loss
  would; nothing drops a real page cache.
- **No discovery.** Peers are added by address.
- **Some operations have no CLI command:** the trash is reachable only over
  MCP and in the desktop app, and the large-file limit (100 MiB) and the
  scan rate limits have no flag.
- **The configuration directory is unused.** `~/.config/psync` is created,
  but nothing reads it; every setting is a flag, an environment variable,
  or a row in the database.
- **There is no database maintenance command.** Backups are taken
  automatically before migrations (see
  [docs/running.md](docs/running.md#upgrades-and-the-database-schema)).

Further, subsystem-specific limitations are listed at the end of
[file-sync.md](docs/file-sync.md#current-limitations),
[git-sync.md](docs/git-sync.md#current-limitations) and
[rules.md](docs/rules.md#current-limitations).

## Licence

psync is released under the [MIT licence](LICENSE).
