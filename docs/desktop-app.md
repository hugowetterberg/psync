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
`--poll-interval` sets how long the tray waits before trying a stopped
daemon again (2 s by default).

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
whose disk is missing) and opens the window where it is dealt with:
conflicts on Conflicts, pairing requests and upgrades on Settings ›
Devices, the rest on Home.

The tray follows the daemon's `StatusService.WatchSyncSummary` stream:
the daemon sends the summary when it changes, so a change shows within
about half a second and an idle tray costs nothing (see
[status.md](status.md)). While the daemon is down the tray tries again
every `--poll-interval`, and recovers when it starts; a daemon too old to
stream is polled at that interval instead.

## The window

The window is a sidebar and a page. The sidebar holds Home, Conflicts
while there are any, every parent folder with its projects, and
Settings. A dot beside each project says how it is doing. Its ring says
whether it needs you: red with conflicts, orange with large files
waiting; otherwise blue while a peer catches up, grey when not synced,
green when all is well. The dot is filled with the ring's colour while
the project is active, and grey while it rests. The machine selector at its top
switches between this machine and its paired peers. A peer that has not
granted this machine admin answers with an error saying so. Every page
works the same on a peer, except that admin is granted and revoked only
on the machine itself.

- **Home** says whether everything is in sync, and lists only what needs
  a person: conflicts, pairing requests, large files waiting for an
  approval by project, peers that need an upgrade and parent folders
  whose disk is missing, each with a button to where it is dealt with.
  Below are the sync activity (see below), the active projects and the
  devices.
- **A parent folder** lists its projects, its rules (those for every
  project in it) and its details: the path, and the ID other machines
  join it with.
- **A project** shows how each peer is doing with it, the directories
  polled instead of watched, and its open conflicts; its rules, with the
  large files waiting for an approval above them (Approve, Ignore, or
  Approve a pattern…); and what peers deleted or overwrote in it, with
  Restore. Its menu pauses the project, which keeps the copy but stops
  syncing it on this machine, or resumes it; a paused project's dot has
  a grey ring. The menu also opts out, which moves the machine's copy to the trash
  after a click in a dialog saying so, or opts in again, restoring the
  copy from the trash within 30 days.
- **Conflicts** lists unresolved conflicts, or all of them, each with both
  versions and a unified diff from the version in place to the loser.
  Keep current, Restore loser and Keep both resolve it as
  `psync conflict resolve` does.
- **Settings** holds what is rarely needed. Devices lists the peers,
  pairing requests first; Accept approves a request, Forget removes a
  peer, Manage switches the window to it, and its fingerprint, addresses
  and admin access are under Advanced. Add device finds a fingerprint at
  an address and pins it only once approved. Folders adds a directory as
  a new parent folder, as `psync folder add` does, or joins one other
  machines have, as `psync folder join` does; Look up offers the folders
  that this machine and the peers that granted it admin have and the
  selected machine lacks. Global rules, Trash, Rule history, Appearance
  and Diagnostics (the daemon, polled directories, stale locks) complete
  it.

**Sync activity**, on Home and on a project's Overview, is a bar chart of
what file sync moved: the last hour in five-minute bars, or the last 24
hours in hourly ones, in bytes or in files, both ways, received or sent.
On Home the bars are stacked by project, the busiest on top, and the
eight busiest have a colour each; clicking a project in the legend shows
it alone, and others clicked join it, until all are clicked off again. Bytes are on a logarithmic scale: a
bar's height follows the logarithm of its total, and each project takes
its share of that height. The current bar is drawn lighter and grows as
files move: the panel follows the daemon's `WatchSyncActivity` stream
while its page is on screen. Pointing at a bar gives its total; clicking
it lists the files that moved then, with the way, the peer and the bytes.
At the top right of the page, the time to reconcile is how long a change
took to be in place on the other machine, smoothed over the last minute,
over a sparkline of the last hour, a bar a minute. It follows the
panel's direction: outgoing is this machine's changes reaching its
peers, incoming is peers' changes reaching it, as each peer timed and
reported them, and both is the two together. On a developer machine
whose changes mostly come from another, incoming is the one to watch. The toggles are kept in the preferences.

Rules are edited where they apply: global ones in Settings, a folder's
on the folder, a project's on the project, where the rules inherited
from the wider scopes are listed too, folded, with a link to where they
are edited. A project rule's menu also moves it to the parent folder or
makes it global, and a folder rule's makes it global (approvals stay in
their project). A change shows a note at the foot of the window with Undo.
The rule history, with changes made here (as `app`), over MCP (as `mcp`),
from the CLI and by peers, opens from History on a folder or project,
for that scope, or in Settings for all of it; Undo puts a rule back as
it was before a change. Approving a peer, granting admin and opting out
ask for a click in a dialog, the app's counterpart of the CLI's TTY
prompt.

The look is the app's own Fyne theme (`appui.Theme`): the default fonts
and icons, a blue accent, softer corners and more room. Settings ›
Appearance makes it light or dark, or follows the desktop (Automatic, at
first); the choice is kept in the app's preferences. The sidebar's
divider can be dragged, and its width is kept in the preferences too; in
a small window the sidebar keeps to about a third of it. Narrow pages
adapt rather than overlap: a row gives up its quiet details first (a
project's folder, then a state or a time) and cuts its name short last,
cards and a panel's title and controls stack, and a page squeezed
narrower than even that scrolls sideways. On Wayland the
window's app id, which window rules match as its class, is the app ID,
`se.wetterberg.psync`. The window loads
only when it is shown or something changed: on a page change, after an
action, and when the tray sees the state change.

## Local API

The app uses the same local API as the CLI. Three calls exist for it:
`ConflictService.GetConflict` (both versions of a conflict and their
diff), `TrashService` (`ListTrash` and `RestoreTrash`) and
`StatusService.GetSyncSummary`. Being on the local API, they are also
served to peers granted admin.
