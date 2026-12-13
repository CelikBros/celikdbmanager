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
# The lab machine is prepared once with lab/setup-debian.sh (or
# lab/setup-ubuntu.sh). CDM_LAB names another lab machine and CDM_LAB_ENV
# another settings file inside it, for example:
#
#   CDM_LAB=CelikDBManager-Lab2 CDM_LAB_ENV=/root/celikdbmanager-lab-pg18.env lab/conformance.sh
set -euo pipefail

LAB="${CDM_LAB:-CelikDBManager-Lab}"
LAB_ENV="${CDM_LAB_ENV:-/root/celikdbmanager-lab.env}"
case "$LAB_ENV" in
/*) ;;
*)
	echo "CDM_LAB_ENV must be an absolute path inside the lab machine." >&2
	exit 1
	;;
esac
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
	# The package's directory, where the program runs, as go test runs it:
	# some tests read files beside their source.
	echo "$dir" >"$out/$name.dir"
	built=$((built + 1))
done
if [ "$built" -eq 0 ]; then
	echo "No lab tests found." >&2
	exit 1
fi

win="$(cd "$out" && pwd -W)"
src="$(pwd -W)"
MSYS_NO_PATHCONV=1 wsl -d "$LAB" -u root --exec bash -c '
set -euo pipefail
dir="$(wslpath -a "$1")"; src="$(wslpath -a "$2")"; env="$3"; shift 3
set -a; . "$env"; set +a
export CDM_LAB_REQUIRED=1
status=0
for t in "$dir"/*.test; do
	echo "== $(basename "$t" .test)"
	# A time limit for each program, so that a test that hangs ends with
	# the stack of every goroutine instead of holding the lab; a -test.timeout
	# of the caller, given later, overrides it.
	(cd "$src/$(cat "${t%.test}.dir")" && "$t" -test.count=1 -test.timeout=20m "$@") || status=1
done
exit $status
' lab "$win" "$src" "$LAB_ENV" "$@"
