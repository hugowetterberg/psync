#!/usr/bin/env bash
# Install or upgrade psync on this Linux machine from this checkout.
#
# Builds psync (and psync-app, unless --no-app) with go install, writes the
# systemd user unit, and enables and (re)starts the daemon. Run it again
# after pulling to upgrade. It never needs root and never touches the
# firewall.
#
#   scripts/linux-install.sh [--no-app] [--linger]
#
#   --no-app   skip the desktop app (headless machines, or no GL headers)
#   --linger   run loginctl enable-linger so the daemon runs without a login
set -euo pipefail

app=1
linger=0
for arg in "$@"; do
	case "$arg" in
	--no-app) app=0 ;;
	--linger) linger=1 ;;
	-h | --help)
		sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	*)
		echo "unknown argument: $arg" >&2
		exit 2
		;;
	esac
done

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$repo"

die() {
	echo "error: $*" >&2
	exit 1
}

command -v go >/dev/null || die "go is not installed (psync needs $(sed -n 's/^go //p' go.mod) or later)"
command -v systemctl >/dev/null || die "no systemctl; run 'psync daemon' some other way"
command -v git >/dev/null || echo "warning: git is not on PATH; the daemon will sync repositories as plain files" >&2

if [[ $app == 1 ]] && ! pkg-config --exists gl x11 wayland-client xkbcommon 2>/dev/null; then
	cat >&2 <<-'EOF'
		error: the GL, X11 and Wayland headers that psync-app needs are missing.
		  Arch:          sudo pacman -S --needed base-devel mesa libx11 libxcursor libxrandr libxinerama libxi libxxf86vm wayland libxkbcommon
		  Debian/Ubuntu: sudo apt install gcc pkg-config libgl1-mesa-dev xorg-dev libwayland-dev libxkbcommon-dev
		Or rerun with --no-app to install only the daemon.
	EOF
	exit 1
fi

bindir=$(go env GOBIN)
[[ -n $bindir ]] || bindir="$(go env GOPATH)/bin"

echo "==> building psync into $bindir"
CGO_ENABLED=0 go install ./cmd/psync
if [[ $app == 1 ]]; then
	echo "==> building psync-app into $bindir"
	go install ./cmd/psync-app
fi

case ":$PATH:" in
*":$bindir:"*) ;;
*) echo "warning: $bindir is not on PATH; add it to use the psync command" >&2 ;;
esac

unitdir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
echo "==> writing $unitdir/psync.service"
mkdir -p "$unitdir"
"$bindir/psync" systemd unit >"$unitdir/psync.service"
systemctl --user daemon-reload
systemctl --user enable psync.service >/dev/null

# The unit is Type=notify, so this returns once the database is migrated
# and the local API is listening. restart also covers an upgrade.
echo "==> starting the daemon"
systemctl --user restart psync.service

if [[ $linger == 1 ]]; then
	echo "==> enabling linger for $USER"
	loginctl enable-linger
fi

if [[ $app == 1 ]] && [[ -n ${WAYLAND_DISPLAY:-}${DISPLAY:-} ]]; then
	if pkill -x psync-app; then
		echo "==> restarting psync-app"
		sleep 1
	else
		echo "==> starting psync-app"
	fi
	setsid -f "$bindir/psync-app" >/dev/null 2>&1
fi

echo
"$bindir/psync" info
cat <<EOF

psync is running: journalctl --user -u psync -f

Peers connect on TCP 8486. Over Tailscale that works if tailscale0 is in a
trusted firewall zone. For the LAN, open the port yourself, e.g.
  sudo firewall-cmd --zone=public --add-port=8486/tcp --permanent && sudo firewall-cmd --reload
Pair with another machine: psync peer add <address> (see docs/running.md).
EOF
