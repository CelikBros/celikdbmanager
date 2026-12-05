#!/usr/bin/env bash
# Runs the tests that need real engines against the lab machine.
#
# Run it from the developer's machine (Git Bash on Windows). It builds, for
# Linux, the test program of every package whose tests read the lab's
# CDM_LAB_ variables (the drivers' conformance tests, and the program's own
# test through HTTP), and runs them inside the lab machine, where the engines
# listen. Arguments are passed to the test programs, for example:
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
for dir in $(grep -rl --include='*_test.go' 'CDM_LAB_' cmd internal 2>/dev/null | xargs -n1 dirname | sort -u); do
	# internal/engine/postgres -> internal-engine-postgres
	name="$(echo "$dir" | tr '/' '-')"
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o "$out/$name.test" "./$dir"
	built=$((built + 1))
done
if [ "$built" -eq 0 ]; then
	echo "No lab tests found." >&2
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
	# A time limit for each program, so that a test that hangs ends with
	# the stack of every goroutine instead of holding the lab; a -test.timeout
	# of the caller, given later, overrides it.
	"$t" -test.count=1 -test.timeout=20m "$@" || status=1
done
exit $status
' lab "$win" "$@"
