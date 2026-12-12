#!/usr/bin/env bash
# Starts the program in its panel way and the stand-in door in front of it,
# inside the lab machine, as root, for the browser tests of the panel way's
# screens. Tests only: nothing here is part of the product's release.
#
#   start.sh DIR
#
# DIR holds two programs built for the lab, celikdbmanager (./cmd/celikdbmanager)
# and door (./lab/door), and the folder web: the screens' files as the build
# wrote them, which the door serves. The connection comes from the environment, never from
# the command line: CDM_DOOR_DRIVER, CDM_DOOR_VALUES, CDM_DOOR_SECRET, and
# optionally CDM_DOOR_LISTEN (default 127.0.0.1:8490), CDM_DOOR_HOOKS and
# CDM_DOOR_PANEL (default 127.0.0.1:0) and the door's other variables
# (lab/door/main.go). From Windows, pass them with WSLENV.
#
# It makes two accounts, cdmtest_dtool (the program's) and cdmtest_dpanel (the
# panel's, the only one the program lets in), a folder of its own under /tmp,
# starts the program as the first and the door as the second, and prints the
# door's line "DOOR READY http://127.0.0.1:PORT/ HOOKS http://127.0.0.1:PORT/
# PANEL http://127.0.0.1:PORT/": the door's address, the tests' hooks, and the
# stand-in panel's page the browser enters from. It runs until its standard
# input is closed (or it is stopped, or the
# door or the program ends); then it stops the door (which ends its sign-in)
# and the program, removes the accounts and the folder, and says what is gone.
set -euo pipefail

[ "$(id -u)" -eq 0 ] || { echo "start.sh: run this as root inside the lab machine" >&2; exit 1; }
[ $# -eq 1 ] || { echo "usage: start.sh DIR" >&2; exit 2; }
dir=$1
for v in CDM_DOOR_DRIVER CDM_DOOR_VALUES CDM_DOOR_SECRET; do
	[ -n "${!v:-}" ] || { echo "start.sh: $v is not set" >&2; exit 2; }
done
export CDM_DOOR_LISTEN="${CDM_DOOR_LISTEN:-127.0.0.1:8490}"
export CDM_DOOR_HOOKS="${CDM_DOOR_HOOKS:-127.0.0.1:0}"
export CDM_DOOR_PANEL="${CDM_DOOR_PANEL:-127.0.0.1:0}"
[ -f "$dir/web/index.html" ] || { echo "start.sh: $dir/web/index.html is missing" >&2; exit 2; }
tool=cdmtest_dtool
panel=cdmtest_dpanel
for a in $tool $panel; do
	if getent passwd $a >/dev/null || getent group $a >/dev/null; then
		echo "start.sh: refused: the account $a exists; another run is going or was cut short" >&2
		exit 1
	fi
done

work=$(mktemp -d /tmp/cdmtest-door-XXXXXX)
program_pid=
door_pid=
say() { printf 'start.sh: %s\n' "$*"; }
cleanup() {
	status=$?
	trap - EXIT INT TERM HUP
	if [ -n "$door_pid" ] && kill -0 "$door_pid" 2>/dev/null; then
		kill -TERM "$door_pid" 2>/dev/null || true
		wait "$door_pid" 2>/dev/null || true
	fi
	if [ -n "$program_pid" ] && kill -0 "$program_pid" 2>/dev/null; then
		kill -TERM "$program_pid" 2>/dev/null || true
		wait "$program_pid" 2>/dev/null || true
	fi
	for a in $tool $panel; do
		pkill -KILL -u "$a" 2>/dev/null || true
		userdel "$a" 2>/dev/null || true
		groupdel "$a" 2>/dev/null || true
	done
	rm -rf "$work"
	for a in $tool $panel; do
		if getent passwd "$a" >/dev/null || getent group "$a" >/dev/null; then say "STILL THERE: the account $a"; status=1; fi
	done
	if [ -e "$work" ]; then say "STILL THERE: $work"; status=1; fi
	say "gone: the program, the door, the accounts $tool and $panel, $work"
	exit "$status"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

for a in $tool $panel; do
	useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$a"
done
chmod 0755 "$work"
install -m 0755 "$dir/celikdbmanager" "$dir/door" "$work/"
cp -R "$dir/web" "$work/web"
chmod -R u=rwX,go=rX "$work/web"
# The program's folder for its sockets: its own, in the panel's group, with
# the setgid bit, so that its sockets are the panel's group's (mode 0660).
install -d -o $tool -g $panel -m 2750 "$work/sock"

setpriv --reuid=$tool --regid=$tool --init-groups env -i PATH=/usr/bin:/bin \
	"$work/celikdbmanager" -panel -panel-user $panel \
	-http-socket "$work/sock/http.sock" -control-socket "$work/sock/control.sock" >"$work/program.log" 2>&1 &
program_pid=$!
for _ in $(seq 1 100); do
	[ -S "$work/sock/control.sock" ] && [ -S "$work/sock/http.sock" ] && break
	kill -0 "$program_pid" 2>/dev/null || break
	sleep 0.1
done
if ! [ -S "$work/sock/control.sock" ]; then
	say "the program did not start:"; cat "$work/program.log"; exit 1
fi
say "$(head -n 1 "$work/program.log")"

# The door gets the connection's variables (and the secret) from this
# environment; the program got none of them.
CDM_DOOR_CONTROL="$work/sock/control.sock" CDM_DOOR_HTTP="$work/sock/http.sock" CDM_DOOR_WEB="$work/web" \
	setpriv --reuid=$panel --regid=$panel --init-groups "$work/door" &
door_pid=$!
unset CDM_DOOR_SECRET

# Until the standard input closes, or the door or the program ends.
while kill -0 "$door_pid" 2>/dev/null && kill -0 "$program_pid" 2>/dev/null; do
	if read -r -t 1 _; then
		continue
	elif [ $? -le 128 ]; then
		break
	fi
done
say "stopping"
