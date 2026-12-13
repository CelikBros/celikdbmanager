#!/usr/bin/env bash
# Starts the program in its stand-alone way inside the lab machine, as root,
# for the browser tests of the export and import screens (e2e/transfer.spec.ts):
# an export and an import run the engines' own client programs, which the lab
# has and this computer may not. Tests only: nothing here is part of the
# product's release.
#
#   standalone.sh PROGRAM PORT
#
# PROGRAM is the program built for the lab (./cmd/celikdbmanager, with the
# screens' files embedded). It makes the account cdmtest_wstool, a folder of
# its own under /tmp, starts the program as that account on 127.0.0.1:PORT
# with its data directory in that folder, and prints "STANDALONE READY
# http://127.0.0.1:PORT/" and then the one-time setup code on a line of its
# own, "SETUP CODE <code>": the browser reaches the program through the lab's
# forwarding, from another account, so the first screen asks for it. It runs
# until its standard input is closed (or it is stopped, or the program ends);
# then it stops the program, removes the account and the folder, and says
# what is gone.
set -euo pipefail

[ "$(id -u)" -eq 0 ] || { echo "standalone.sh: run this as root inside the lab machine" >&2; exit 1; }
[ $# -eq 2 ] || { echo "usage: standalone.sh PROGRAM PORT" >&2; exit 2; }
program=$1
port=$2
[[ "$port" =~ ^[1-9][0-9]{0,4}$ ]] || { echo "standalone.sh: not a port: $port" >&2; exit 2; }
[ -f "$program" ] || { echo "standalone.sh: $program is missing" >&2; exit 2; }
tool=cdmtest_wstool
if getent passwd $tool >/dev/null || getent group $tool >/dev/null; then
	echo "standalone.sh: refused: the account $tool exists; another run is going or was cut short" >&2
	exit 1
fi

work=$(mktemp -d /tmp/cdmtest-standalone-XXXXXX)
program_pid=
say() { printf 'standalone.sh: %s\n' "$*"; }
cleanup() {
	status=$?
	trap - EXIT INT TERM HUP
	if [ -n "$program_pid" ] && kill -0 "$program_pid" 2>/dev/null; then
		kill -TERM "$program_pid" 2>/dev/null || true
		wait "$program_pid" 2>/dev/null || true
	fi
	pkill -KILL -u "$tool" 2>/dev/null || true
	userdel "$tool" 2>/dev/null || true
	groupdel "$tool" 2>/dev/null || true
	rm -rf "$work"
	if getent passwd "$tool" >/dev/null || getent group "$tool" >/dev/null; then say "STILL THERE: the account $tool"; status=1; fi
	if [ -e "$work" ]; then say "STILL THERE: $work"; status=1; fi
	say "gone: the program, the account $tool, $work"
	exit "$status"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$tool"
chmod 0755 "$work"
install -m 0755 "$program" "$work/celikdbmanager"
install -d -o "$tool" -g "$tool" -m 0700 "$work/data"

setpriv --reuid="$tool" --regid="$tool" --init-groups env -i PATH=/usr/bin:/bin \
	"$work/celikdbmanager" -listen "127.0.0.1:$port" -data "$work/data" >"$work/program.log" 2>&1 &
program_pid=$!
for _ in $(seq 1 100); do
	grep -q 'is running at' "$work/program.log" 2>/dev/null && [ -s "$work/data/setup-code.txt" ] && break
	kill -0 "$program_pid" 2>/dev/null || break
	sleep 0.1
done
if ! grep -q 'is running at' "$work/program.log" || ! [ -s "$work/data/setup-code.txt" ]; then
	say "the program did not start:"; cat "$work/program.log"; exit 1
fi
say "$(head -n 1 "$work/program.log")"
echo "STANDALONE READY http://127.0.0.1:$port/"
echo "SETUP CODE $(head -n 1 "$work/data/setup-code.txt")"

# Until the standard input closes, or the program ends.
while kill -0 "$program_pid" 2>/dev/null; do
	if read -r -t 1 _; then
		continue
	elif [ $? -le 128 ]; then
		break
	fi
done
say "stopping"
