#!/usr/bin/env bash
# Runs the stand-in door's lab test (door_lab_linux_test.go) against the lab
# machine: it builds, for Linux, the program, the door and the door's test
# program, and runs the test inside the lab machine as root, where it starts
# them with start.sh as a browser test does. Tests only.
#
#   lab/door/check.sh [-test.v ...]
#
# The lab is shared: take the lab's lock before running it.
set -euo pipefail

if [ "${1:-}" = "--inside" ]; then
	dir="$2"
	shift 2
	set -a
	# shellcheck disable=SC1091
	. /root/celikdbmanager-lab.env
	set +a
	export CDM_LAB_REQUIRED=1 CDM_DOOR_BIN="$dir" CDM_DOOR_START="$dir/start.sh"
	"$dir/door.test" -test.count=1 -test.timeout=10m "$@"
	exit $?
fi

LAB="${CDM_LAB:-CelikDBManager-Lab}"
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/bin/lab-door"
rm -rf "$out"
mkdir -p "$out"
cd "$root"
# The compiler is a Windows program: give it the folder's Windows form.
win_out="$(cd "$out" && pwd -W)"
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$win_out/celikdbmanager" ./cmd/celikdbmanager
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$win_out/door" ./lab/door
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o "$win_out/door.test" ./lab/door
cp lab/door/start.sh "$out/start.sh"
# The door serves a folder of screen files; the test needs only an index.
mkdir -p "$out/web"
printf '<!doctype html><title>door check</title>\n' >"$out/web/index.html"

export MSYS_NO_PATHCONV=1
win_script="$(cd "$root/lab/door" && pwd -W)/check.sh"
lab_out="$(wsl -d "$LAB" -u root --exec wslpath -a "$win_out")"
lab_script="$(wsl -d "$LAB" -u root --exec wslpath -a "$win_script")"
wsl -d "$LAB" -u root --exec bash "$lab_script" --inside "$lab_out" "$@"
