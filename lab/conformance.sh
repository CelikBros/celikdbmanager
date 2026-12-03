#!/usr/bin/env bash
# Runs the drivers' tests against the real engines of the lab machine.
#
# Run it from the developer's machine (Git Bash on Windows). It builds each
# driver's test program for Linux and runs it inside the lab machine, where the
# engines listen. Arguments are passed to the test programs, for example:
#
#   lab/conformance.sh -test.run 'Conformance/Read' -test.v
#
# The lab machine is prepared once with lab/setup-debian.sh.
set -euo pipefail

LAB="${CDM_LAB:-CelikDBManager-Lab}"
root="$(cd "$(dirname "$0")/.." && pwd)"
out="$root/bin/lab"
rm -rf "$out"
mkdir -p "$out"
cd "$root"

built=0
for dir in internal/engine/*/; do
	name="$(basename "$dir")"
	ls "$dir"*_test.go >/dev/null 2>&1 || continue
	grep -lq 'CDM_LAB_' "$dir"*_test.go 2>/dev/null || continue
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o "$out/$name.test" "./$dir"
	built=$((built + 1))
done
if [ "$built" -eq 0 ]; then
	echo "No driver tests found." >&2
	exit 1
fi

export MSYS_NO_PATHCONV=1
win="$(cd "$out" && pwd -W)"
wsl -d "$LAB" -u root --exec bash -c '
set -euo pipefail
dir="$(wslpath -a "$1")"; shift
set -a; . /root/celikdbmanager-lab.env; set +a
export CDM_LAB_REQUIRED=1
status=0
for t in "$dir"/*.test; do
	echo "== $(basename "$t" .test)"
	"$t" -test.count=1 "$@" || status=1
done
exit $status
' lab "$win" "$@"
