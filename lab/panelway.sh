#!/usr/bin/env bash
# Runs the tests of the panel way (the program run inside the hosting panel)
# against the lab machine: the control API's own tests, the command's, and the
# program's, among them those that need root, other accounts and the real
# engines (internal/app/panelway_lab_linux_test.go), and the transfer stage's,
# whose client programs are tied to the tool by Linux's own means
# (internal/core/transfer/proc_linux_test.go, runner_linux_test.go).
#
# Run it from the developer's machine (Git Bash on Windows). It builds the
# test programs for Linux, then runs itself inside the lab machine as root with
# --inside. Arguments are passed to the test programs, for example:
#
#   lab/panelway.sh -test.run 'Panel|Peer|Handed|Socket' -test.v
#
# The tests make the accounts they need (named cdmtest_p...) and remove them;
# this script checks afterwards that none is left. The lab is shared: take the
# lab's lock before running it. CDM_LAB names another lab machine and
# CDM_LAB_ENV another settings file inside it (see lab/conformance.sh).
set -euo pipefail

if [ "${1:-}" = "--inside" ]; then
	dir="$2"
	env="$3"
	shift 3
	set -a
	# shellcheck disable=SC1090
	. "$env"
	set +a
	export CDM_LAB_REQUIRED=1
	status=0
	for t in "$dir"/*.test; do
		echo "== $(basename "$t" .test)"
		"$t" -test.count=1 -test.timeout=20m "$@" || status=1
	done
	if getent passwd | grep -q '^cdmtest_p'; then
		echo "accounts left behind:" >&2
		getent passwd | grep '^cdmtest_p' >&2
		status=1
	else
		echo "== no test account is left"
	fi
	exit $status
fi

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
out="$root/bin/lab-panelway"
rm -rf "$out"
mkdir -p "$out"
cd "$root"
# The compiler is a Windows program: give it the folder's Windows form, which
# holds whether or not the shell converts paths for it.
win_out="$(cd "$out" && pwd -W)"
for pkg in internal/app internal/core/control internal/core/transfer cmd/celikdbmanager; do
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o "$win_out/$(echo "$pkg" | tr '/' '-').test" "./$pkg"
done

win_script="$(cd "$root/lab" && pwd -W)/panelway.sh"
lab_out="$(MSYS_NO_PATHCONV=1 wsl -d "$LAB" -u root --exec wslpath -a "$win_out")"
lab_script="$(MSYS_NO_PATHCONV=1 wsl -d "$LAB" -u root --exec wslpath -a "$win_script")"
MSYS_NO_PATHCONV=1 wsl -d "$LAB" -u root --exec bash "$lab_script" --inside "$lab_out" "$LAB_ENV" "$@"
