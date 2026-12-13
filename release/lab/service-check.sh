#!/bin/sh
# The release's real-system check of the service unit, run as root inside the
# lab machine (lab/setup-debian.sh prepared its engines):
#
#   service-check.sh DIR VERSION [idle]
#
# DIR holds the release's archive, manifest and signature, the public key as
# release.pub.pem, and two programs built for the lab: release-verify and
# servicecheck (release/lab/servicecheck). The script verifies the release as
# a carrier would, installs the program and the archive's unit exactly as the
# unit's header says, starts it, shows what the sandbox holds, drives the
# program through servicecheck (setup, the engines, sign-out and sign-in, an
# export and an import on each engine, which the sandbox must refuse as
# client_blocked, and with "idle" the idle end), shows that a unit with the
# same sandbox cannot start a shell, and removes everything it made, also when
# a step fails.
# It refuses to run where the service is already installed.
set -eu

[ "$(id -u)" -eq 0 ] || { echo "run this as root inside the lab machine" >&2; exit 1; }
[ $# -ge 2 ] || { echo "usage: service-check.sh DIR VERSION [idle]" >&2; exit 2; }
dir=$1
version=$2
idle=${3:-}
name=celikdbmanager-$version-linux-amd64
unit=/etc/systemd/system/celikdbmanager.service
libdir=/usr/local/lib/celikdbmanager
state=/var/lib/private/celikdbmanager
port=8480
# servicecheck's import account and database on each engine (transfers.go).
account=cdmtest_svc_import

say() { printf 'service-check: %s\n' "$*"; }

for p in "$unit" "$libdir" "$state" /var/lib/celikdbmanager; do
	[ ! -e "$p" ] && [ ! -L "$p" ] || { echo "refused: $p exists; this machine already has the service" >&2; exit 1; }
done
if ss -Hltn "sport = :$port" | grep -q .; then
	echo "refused: port $port is taken on this machine (machines under WSL share one network)" >&2
	exit 1
fi

work=$(mktemp -d /tmp/cdm-service-check.XXXXXX)
cleanup() {
	status=$?
	say "removing what this check made"
	systemctl stop celikdbmanager.service 2>/dev/null || true
	systemctl stop cdm-shell-probe.service cdm-shell-control.service 2>/dev/null || true
	rm -f "$unit"
	systemctl daemon-reload
	systemctl reset-failed celikdbmanager.service cdm-shell-probe.service cdm-shell-control.service 2>/dev/null || true
	rm -rf "$libdir" "$state" "$work"
	rm -f /var/lib/celikdbmanager
	# The import account servicecheck makes on each engine, and its database.
	pgport=$(sed -n 's/^CDM_LAB_PG_PORT=//p' /root/celikdbmanager-lab.env)
	msock=$(sed -n 's/^CDM_LAB_MARIADB_SOCKET=//p' /root/celikdbmanager-lab.env)
	(cd / && printf 'DROP DATABASE IF EXISTS %s WITH (FORCE);\nDROP ROLE IF EXISTS %s;\n' "$account" "$account" |
		runuser -u postgres -- psql -p "$pgport" -X -q -v ON_ERROR_STOP=1 -f -) || status=1
	printf "DROP DATABASE IF EXISTS %s;\nDROP USER IF EXISTS '%s'@'%%';\n" "$account" "$account" |
		mariadb -S "$msock" -u root --batch || status=1
	if [ "$(cd / && runuser -u postgres -- psql -p "$pgport" -X -At -c "SELECT count(*) FROM pg_roles WHERE rolname = '$account'")" = 0 ] &&
		[ "$(cd / && runuser -u postgres -- psql -p "$pgport" -X -At -c "SELECT count(*) FROM pg_database WHERE datname = '$account'")" = 0 ] &&
		[ "$(mariadb -S "$msock" -u root --batch --skip-column-names -e "SELECT COUNT(*) FROM mysql.user WHERE user = '$account'")" = 0 ] &&
		[ "$(mariadb -S "$msock" -u root --batch --skip-column-names -e "SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = '$account'")" = 0 ]; then
		say "gone: the import account $account and its database on each engine"
	else
		say "STILL THERE: the import account $account or its database"; status=1
	fi
	for p in "$unit" "$libdir" "$state" /var/lib/celikdbmanager "$work"; do
		if [ -e "$p" ] || [ -L "$p" ]; then say "STILL THERE: $p"; status=1; else say "gone: $p"; fi
	done
	if systemctl list-units --all --no-legend 'celikdbmanager*' 'cdm-shell-*' | grep -q .; then
		say "STILL LOADED:"; systemctl list-units --all --no-legend 'celikdbmanager*' 'cdm-shell-*'; status=1
	else
		say "gone: every unit this check made"
	fi
	exit $status
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

say "verifying the release as a carrier would"
cp "$dir/$name.tar.gz" "$dir/$name.manifest" "$dir/$name.manifest.sig" "$dir/release.pub.pem" \
	"$dir/release-verify" "$dir/servicecheck" "$work/"
chmod 0755 "$work/release-verify" "$work/servicecheck"
"$work/release-verify" -public-key "$work/release.pub.pem" -manifest "$work/$name.manifest" \
	-signature "$work/$name.manifest.sig" -archive "$work/$name.tar.gz" -version "$version" -os linux -arch amd64
(cd "$work" && sha256sum -c "$dir/$name.tar.gz.sha256" >/dev/null && echo "service-check: sha256sum -c agrees")

say "installing as the unit's header says"
tar -xzf "$work/$name.tar.gz" -C "$work"
cat "$work/$name/RELEASE"
install -d -o root -g root -m 0755 "$libdir"
install -o root -g root -m 0755 "$work/$name/celikdbmanager" "$libdir/celikdbmanager"
install -o root -g root -m 0644 "$work/$name/systemd/celikdbmanager.service" "$unit"
systemctl daemon-reload
systemctl start celikdbmanager.service
sleep 2
systemctl is-active celikdbmanager.service
pid=$(systemctl show -p MainPID --value celikdbmanager.service)
say "running as process $pid"
journalctl -u celikdbmanager.service -o cat --no-pager | tail -n 5

say "what the sandbox holds"
grep -E '^(Uid|Gid|NoNewPrivs|Seccomp|Seccomp_filters|CapInh|CapPrm|CapEff|CapBnd|CapAmb):' "/proc/$pid/status"
grep -E 'core file|processes|open files' "/proc/$pid/limits"
systemctl show -p User -p DynamicUser -p MemoryDenyWriteExecute -p ProtectSystem -p NoNewPrivileges \
	-p MemoryHigh -p MemoryMax -p MemorySwapMax -p TasksMax -p IPAddressDeny -p IPAddressAllow celikdbmanager.service
stat -c '%a uid=%u %n' "$state"
say "listening sockets of the process"
ss -Hltnp | grep "pid=$pid," || true
say "exposure as systemd rates it, and the checks it does not count as passed"
systemd-analyze security celikdbmanager.service --no-pager >"$work/security" || true
grep -v '^✓' "$work/security" | grep -E '^(✗|→)' || true

say "driving the program"
# A copy of the code, in this check's own folder (mode 0700), to look for it
# in the journal afterwards; it is never printed or passed as an argument.
cp "$state/setup-code.txt" "$work/code"
# With the data folder and the process, servicecheck also starts an export and
# an import on each engine, which the unit's sandbox must refuse as
# client_blocked (release/lab/servicecheck/transfers.go).
"$work/servicecheck" -base "http://127.0.0.1:$port" -code-file "$state/setup-code.txt" \
	-env /root/celikdbmanager-lab.env -version "${version#v}" -data "$state" -pid "$pid" ${idle:+-idle}
if journalctl -u celikdbmanager.service -o cat --no-pager | grep -qFf "$work/code"; then
	say "FAILED: the setup code is in the journal"; exit 1
fi
say "the journal holds no setup code"
systemctl is-active celikdbmanager.service
say "restarts so far: $(systemctl show -p NRestarts --value celikdbmanager.service)"

say "a unit with the same sandbox cannot start a shell"
# The unit's own sandbox lines, each passed whole as one property.
sed -n '/^\[Service\]/,/^\[Install\]/p' "$unit" | grep -E '^[A-Z][A-Za-z]+=' |
	grep -vE '^(ExecStart|Restart|RestartSec|Type|StateDirectory|StateDirectoryMode)=' >"$work/props"
set --
while IFS= read -r line; do set -- "$@" -p "$line"; done <"$work/props"
if systemd-run --wait --collect --pipe --unit=cdm-shell-probe "$@" /bin/sh -c 'echo a shell ran' 2>&1; then
	say "FAILED: a shell started under the sandbox"; exit 1
fi
say "the shell was refused (above)"
# The control: the same sandbox without the two execution lines runs it.
set --
while IFS= read -r line; do
	case $line in NoExecPaths=* | ExecPaths=*) ;; *) set -- "$@" -p "$line" ;; esac
done <"$work/props"
systemd-run --quiet --wait --collect --pipe --unit=cdm-shell-control "$@" /bin/sh -c 'echo control: the shell ran without the execution lines'
say "done"
