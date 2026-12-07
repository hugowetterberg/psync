# Remote admin

A headless machine has no desktop app. It is administered from another
machine, over the mutual-TLS peer connection the two already have: the
workstation's app or CLI talks to its own daemon, which forwards the call
to the headless peer, which runs it if it granted the workstation admin.

## Granting admin

Admin is granted on the machine being administered, and only there:

```
psync peer grant-admin <id>
```

`grant-admin` takes a peer ID or a unique prefix of it, as `psync peer list`
shows it, and like approving a peer asks for confirmation on a terminal.
`--yes` (`-y`) grants without asking, for scripts and setups without one;
forwarded from a peer it is refused like any grant.
Admin can also be granted while approving: `psync peer add --grant-admin`
and `psync peer accept --grant-admin`. `peer list` shows an admin peer as
`paired, admin`. Only an approved peer can be granted admin.

`psync peer revoke-admin <id>` withdraws the grant, and `psync peer forget`
drops it with the peer. Either takes effect at once: the peer's calls in
flight, open streams included, end with `permission_denied`.

## Administering a peer

Every command that talks to the daemon takes the global `--remote <id>`
flag (`PSYNC_REMOTE`), which runs it on that peer instead:

```
psync --remote 3F2A9C10 status
psync --remote 3F2A9C10 conflict list
psync --remote 3F2A9C10 rules add '*.iso'
psync --remote 3F2A9C10 peer accept 77B1
```

The ID is one of this machine's peers. Remote admin covers everything the
local CLI and app can do, approving and forgetting the peer's peers
included, with one exception: granting and revoking admin are refused when
forwarded, so a compromised admin peer cannot mint further admins or lock
the owner out. That includes `--grant-admin` on a remote `peer add` or
`peer accept`. Approving a peer remotely still asks for confirmation on
this machine's terminal.

The desktop app does the same when its machine selector names a peer
(see [desktop-app.md](desktop-app.md)).

Forwarding is a single hop: a machine forwards only calls made on its own
socket, never calls that arrived from a peer.

Remote admin needs peer protocol version 4 on both sides. An older peer
is refused as needing an upgrade.

## The audit log

Each machine keeps a log of the remote admin calls peers made on it,
refused ones included: when each call started and ended, the peer it came
from (its fingerprint and the name it had then), the procedure, the
request, and how it ended. Calls made on the machine's own socket are not
logged.

```
psync audit              # newest first
psync audit --follow     # as calls start and end
```

The log keeps the newest 10,000 calls.

## Conflicts

`psync conflict list [--all]` lists file sync conflicts, and
`psync conflict resolve <id> --keep current|loser|both` resolves one:
`current` keeps the version in the tree and moves the loser to the trash,
`loser` puts the loser back and moves the current version to the trash,
and `both` writes the loser next to the file for a manual merge. Both work
with `--remote`.

## How it works

[security.md](security.md#remote-admin) sets out what the grant protects
and why forwarding is safe; this is the mechanism.

- A local API call carries the `Psync-Remote` header with the peer's ID.
  The daemon's socket handler forwards such a call to the peer's admin
  mount, `/admin/<procedure>` on the peer listener, over the peer
  connection with the peer's certificate pinned. The request is the
  Connect protocol message as the client sent it, and the response,
  streams included, is relayed back as it arrives. Every address of the
  peer is tried, last that worked first.
- The admin mount serves the same local API services as the socket. It
  identifies the caller by its client certificate, requires an approved
  peer, and then checks the admin grant on every call, not once per
  connection. It refuses a call that carries `Psync-Remote` itself.
- Every call on the admin mount is registered under the calling peer, so
  that revoking the grant or forgetting the peer cancels it. The call then
  ends with `permission_denied`, whatever the handler made of its
  cancelled context.
- Using the workstation's peer identity on behalf of its socket's caller
  is safe because only the user who owns the daemon can open the socket,
  and that user already holds the identity's private key.
