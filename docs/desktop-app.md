# The desktop app

`psync-app` is the desktop app: a tray icon showing the sync state, and a
window for what needs a person's attention. It is a separate binary from
`psync`, built with cgo and GL (Fyne), so that the daemon stays pure Go and
an app crash never stops syncing. It only ever talks to its own machine's
daemon, on the daemon's unix socket, and works on a headless peer through
that daemon (see [remote-admin.md](remote-admin.md)).

## Building and running

The app needs a C compiler, `pkg-config`, and the GL, X11 and Wayland
development headers and libraries: GLFW, under Fyne, links both X11 and
Wayland by default.

- Arch: `base-devel mesa libx11 libxcursor libxrandr libxinerama libxi
  libxxf86vm wayland libxkbcommon`
- Debian and Ubuntu: `gcc pkg-config libgl1-mesa-dev xorg-dev
  libwayland-dev libxkbcommon-dev`

```
go install ./cmd/psync-app
psync-app
```

It finds the daemon the way the CLI does: `--socket` (`PSYNC_SOCKET`), or
`$XDG_RUNTIME_DIR/psync/psync.sock`, or `psync.sock` in the state
directory given with `--state-dir` (`PSYNC_STATE_DIR`). `--remote <id>`
(`PSYNC_REMOTE`) opens the window on a peer instead of this machine, and
`--poll-interval` sets how often the tray asks the daemon for its state
(2 s by default).

Fyne's tray uses StatusNotifierItem on Linux, so stock GNOME needs the
AppIndicator extension. With a tray, closing the window only hides it; the
tray menu opens it again, and has Quit. The app ships no desktop entry and
nothing starts it at login; add it to your desktop's autostart yourself.

## The tray

The icon is green when synced, blue while a connected peer is behind with
a project or a first scan of a parent folder is running (here, or on a
connected peer, see [first-sync.md](first-sync.md#the-first-scan)), red
when there are unresolved conflicts, and grey when the daemon is not
running. The menu lists what needs attention (conflicts, pairing
requests, large files waiting for an approval, projects syncing, parent
folders in their first scan, peers that need an upgrade, parent folders
whose disk is missing) and opens the window on the matching tab: the
lines about projects and parent folders open Projects.

The tray polls the daemon's `StatusService.GetSyncSummary`, which is
cheap: unlike `GetStatus` it does not look for stale locks. A change shows
within the poll interval. While the daemon is down the tray keeps polling,
and recovers when it starts.

## The window

The machine selector at the top switches between this machine and its
paired peers. A peer that has not granted this machine admin answers
every view with an error saying so. Every view works the same on a peer,
except that admin is granted and revoked only on the machine itself.

- **Overview**: the summary, the demoted directories with why each is
  demoted (a rule, its data files, or the watch limit), and stale locks.
  psync never removes a lock.
- **Folders**: the parent folders, each with the ID the other machines
  join it with. Add makes a directory a new parent folder, as
  `psync folder add` does; Join makes a directory the machine's copy of a
  folder other machines have, as `psync folder join` does, creating it if
  needed. Look up offers the folders that this machine and the peers that
  granted it admin have and the selected machine lacks; a folder only on
  a peer that has not granted admin is joined by typing its ID, which
  `psync folder list` shows there. Each lookup is a remote admin call on
  those peers, so it is made only on a click. On this machine Choose…
  opens a folder dialog; on a peer the path is typed, and is a path on
  the peer. The daemon's refusals, such as a directory Syncthing still
  manages, show under the tabs.
- **Projects**: every project of every parent folder, with the columns of
  `psync status`: the activity state, how long it has been in it, when a
  resting project is next scanned, how far each peer is with it (offline,
  opted out, first scan, syncing or in sync, the words `psync status`
  uses), and its unresolved conflicts. A peer reads first scan while the
  first scan of the project's parent folder is running here or on the
  peer; a daemon too old to report that shows syncing instead. Opt out moves the machine's copy to the trash and
  stops syncing it, after a click in a dialog saying so; the peers keep
  theirs. Opt in takes part again, restoring the copy from the trash
  within 30 days.
- **Conflicts**: unresolved conflicts, or all of them, each with both
  versions and a unified diff from the version in place to the loser.
  Keep current, Restore loser and Keep both resolve it as
  `psync conflict resolve` does.
- **Peers**: every peer, pairing requests first. Accept approves a
  request, Forget removes a peer, and Grant admin and Revoke admin manage
  remote admin. Add a peer finds the fingerprint at an address first, and
  pins it only once approved. Approving a peer and granting admin ask for
  a click in a dialog, the app's counterpart of the CLI's TTY prompt.
- **Large files**: files over the limit waiting for an approval. Approve
  this file approves exactly that path; Approve pattern approves a
  gitignore-syntax pattern in the file's project.
- **Rules**: ignore and demotion rules and approvals, in every tier, to
  add, edit and delete, and below them the rule history, with changes made
  here (as `app`), over MCP (as `mcp`), from the CLI and by peers. Undo
  puts a rule back as it was before a change.
- **Trash**: what peers deleted or overwrote, versions a resolved conflict
  replaced, and opted-out projects, with Restore.

## Local API

The app uses the same local API as the CLI. Three calls exist for it:
`ConflictService.GetConflict` (both versions of a conflict and their
diff), `TrashService` (`ListTrash` and `RestoreTrash`) and
`StatusService.GetSyncSummary`. Being on the local API, they are also
served to peers granted admin.
