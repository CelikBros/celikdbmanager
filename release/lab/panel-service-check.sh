#!/bin/sh
# The real-system check of the panel mode's service units, run as root inside
# the lab machine (lab/setup-debian.sh prepared its engines):
#
#   panel-service-check.sh DIR
#
# DIR holds the program built for the lab (celikdbmanager), panelcheck built
# for the lab (release/lab/panelcheck), and the three unit templates of
# release/systemd (celikdbmanager-panel.service, celikdbmanager-panel-http.socket,
# celikdbmanager-panel-control.socket).
#
# It installs the program and the units under names of its own (cdmtest_panel,
# so that nothing of a real installation is touched), filled in with two test
# accounts: cdmtest_ppanel, the panel's, and cdmtest_pother, a member of the
# panel's group whom only the program's peer check keeps out. It starts the
# socket units, lets the first connection start the service, shows what the
# sandbox holds and that the program listens on nothing but the two sockets
# it was handed, tries both sockets from three accounts, registers sign-ins
# over the control socket and uses them through the HTTP socket against both
# engines over loopback TCP with a password (and the registrations the program
# refuses), drives the largest answers from several sign-ins at once and says
# what the service's memory and tasks came to under the unit's limits, stops
# the service and shows what the sockets do then, stops the socket units, and
# removes everything it made, also when a step fails. It refuses to run where
# any of it already exists.
set -eu

[ "$(id -u)" -eq 0 ] || { echo "run this as root inside the lab machine" >&2; exit 1; }
[ $# -eq 1 ] || { echo "usage: panel-service-check.sh DIR" >&2; exit 2; }
dir=$1
name=cdmtest_panel
svc=$name.service
hsock=$name-http.socket
csock=$name-control.socket
units=/etc/systemd/system
libdir=/usr/local/lib/$name
rundir=/run/$name
panel=cdmtest_ppanel
other=cdmtest_pother

say() { printf 'panel-service-check: %s\n' "$*"; }

for p in "$units/$svc" "$units/$hsock" "$units/$csock" "$libdir" "$rundir"; do
	[ ! -e "$p" ] && [ ! -L "$p" ] || { echo "refused: $p exists" >&2; exit 1; }
done
for a in $panel $other; do
	if getent passwd $a >/dev/null || getent group $a >/dev/null; then echo "refused: the account $a exists" >&2; exit 1; fi
done

work=$(mktemp -d /tmp/cdmtest-panel-check.XXXXXX)
cleanup() {
	status=$?
	say "removing what this check made"
	systemctl stop "$hsock" "$csock" "$svc" 2>/dev/null || true
	rm -f "$units/$svc" "$units/$hsock" "$units/$csock"
	systemctl daemon-reload
	systemctl reset-failed "$svc" "$hsock" "$csock" 2>/dev/null || true
	rm -rf "$libdir" "$rundir" "$work"
	for a in $other $panel; do
		pkill -KILL -u "$a" 2>/dev/null || true
		userdel "$a" 2>/dev/null || true
		groupdel "$a" 2>/dev/null || true
	done
	for p in "$units/$svc" "$units/$hsock" "$units/$csock" "$libdir" "$rundir" "$work"; do
		if [ -e "$p" ] || [ -L "$p" ]; then say "STILL THERE: $p"; status=1; else say "gone: $p"; fi
	done
	for a in $other $panel; do
		if getent passwd "$a" >/dev/null || getent group "$a" >/dev/null; then say "STILL THERE: the account $a"; status=1; else say "gone: the account $a"; fi
	done
	if systemctl list-units --all --no-legend "$name*" | grep -q .; then
		say "STILL LOADED:"; systemctl list-units --all --no-legend "$name*"; status=1
	else
		say "gone: every unit this check made"
	fi
	exit $status
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

# The lab's settings, for panelcheck's flow (passed in its environment only).
set -a
. /root/celikdbmanager-lab.env
set +a

say "the accounts: $panel (the panel's) and $other (in the panel's group)"
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin $panel
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin -G $panel $other
chmod 0755 "$work"
install -m 0755 "$dir/panelcheck" "$work/panelcheck"
install -d -o $panel -g $panel -m 0700 "$work/panel"
as() { who=$1; shift; setpriv --reuid="$who" --regid="$who" --init-groups "$@"; }

say "installing the program and the units, filled in"
install -d -o root -g root -m 0755 "$libdir"
install -o root -g root -m 0755 "$dir/celikdbmanager" "$libdir/celikdbmanager"
for kind in .service -http.socket -control.socket; do
	sed -e "s/celikdbmanager-panel/$name/g" -e "s#/usr/local/lib/celikdbmanager/#$libdir/#g" \
		-e "s/@PANEL_USER@/$panel/g" -e "s/@PANEL_GROUP@/$panel/g" \
		"$dir/celikdbmanager-panel$kind" >"$units/$name$kind"
	chmod 0644 "$units/$name$kind"
done
if grep -n '@PANEL_\|celikdbmanager-panel' "$units/$svc" "$units/$hsock" "$units/$csock"; then
	say "FAILED: a placeholder or a name is left (above)"; exit 1
fi
systemctl daemon-reload
systemd-analyze verify "$units/$svc" "$units/$hsock" "$units/$csock" 2>&1 | grep -v '^$' || true

say "starting the socket units"
systemctl start "$hsock" "$csock"
say "socket units: $(systemctl is-active "$hsock") $(systemctl is-active "$csock"); the service: $(systemctl is-active "$svc" || true)"
stat -c '%a %U:%G %n' "$rundir" "$rundir/http.sock" "$rundir/control.sock"
for s in http control; do
	got=$(stat -c '%a %U:%G' "$rundir/$s.sock")
	[ "$got" = "660 root:$panel" ] || { say "FAILED: $s.sock is $got"; exit 1; }
done

say "the panel's account asks the control socket; the first connection starts the service"
as $panel "$work/panelcheck" about -control "$rundir/control.sock"
sleep 1
systemctl is-active "$svc"
pid=$(systemctl show -p MainPID --value "$svc")
say "the service runs as process $pid"
journalctl -u "$svc" -o cat --no-pager | tail -n 3

say "what the sandbox holds"
grep -E '^(Uid|Gid|NoNewPrivs|Seccomp|CapPrm|CapEff|CapBnd|CapAmb):' "/proc/$pid/status"
cat "/proc/$pid/uid_map"
systemctl show -p User -p DynamicUser -p PrivateNetwork -p PrivateUsers -p RestrictAddressFamilies -p ProtectSystem \
	-p NoNewPrivileges -p MemoryDenyWriteExecute -p IPAddressDeny -p IPAddressAllow -p MemoryMax -p MemorySwapMax -p TasksMax "$svc"
say "the descriptors the service was handed"
ls -l "/proc/$pid/fd" | grep socket || true
say "listening sockets of the process: the two handed over, no other"
ss -Hlxp | grep "pid=$pid," || true
listening=$(ss -Hlxp | grep -c "pid=$pid,") || true
[ "$listening" -eq 2 ] || { say "FAILED: the process listens on $listening Unix sockets"; exit 1; }
say "TCP and UDP sockets the process listens on (none):"
if ss -Hltunp | grep "pid=$pid,"; then say "FAILED: the process listens on the network"; exit 1; fi
say "none"

say "the peer check on both sockets"
for s in http control; do
	for who in $panel $other root; do
		if [ "$who" = root ]; then got=$("$work/panelcheck" probe -socket "$rundir/$s.sock" -kind $s); else got=$(as $who "$work/panelcheck" probe -socket "$rundir/$s.sock" -kind $s); fi
		say "$who on the $s socket: $got"
		case "$who:$got" in
		$panel:"ANSWERED HTTP/1.1 200"*) ;;
		$other:RESET | $other:EPIPE | root:RESET | root:EPIPE) ;;
		*) say "FAILED: $who on the $s socket"; exit 1 ;;
		esac
	done
done

# The users the sign-ins are made for (panelcheck's flow): PostgreSQL's plain
# user, MariaDB's test user.
pg_sessions() {
	runuser -u postgres -- psql -X -p "$CDM_LAB_PG_PORT" -qAt -c "SELECT count(*) FROM pg_stat_activity WHERE usename = '$CDM_LAB_PLAIN_USER'"
}
maria_sessions() {
	mariadb --protocol=socket -N -e "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '$CDM_LAB_USER'"
}
pg0=$(pg_sessions)
maria0=$(maria_sessions)
say "sign-ins through the two sockets, to both engines over loopback TCP with a password"
as $panel "$work/panelcheck" flow -control "$rundir/control.sock" -http "$rundir/http.sock" -binding-file "$work/panel/binding"
pg1=$(pg_sessions)
maria1=$(maria_sessions)
say "engine sessions of the sign-ins' users: PostgreSQL $pg0 -> $pg1, MariaDB $maria0 -> $maria1"
[ "$pg1" -gt "$pg0" ] && [ "$maria1" -gt "$maria0" ] || { say "FAILED: the sign-ins have no engine sessions"; exit 1; }

say "the largest answers from several sign-ins at once, under the unit's limits"
cg="/sys/fs/cgroup$(systemctl show -p ControlGroup --value "$svc")"
journalctl -u "$svc" -o cat --no-pager | grep -i 'bounds' | tail -n 1 || true
as $panel "$work/panelcheck" load -control "$rundir/control.sock" -http "$rundir/http.sock" -signins "${CDM_LOAD_SIGNINS:-5}" -rounds "${CDM_LOAD_ROUNDS:-3}"
say "memory: limit $(cat "$cg/memory.max"), swap limit $(cat "$cg/memory.swap.max"), now $(cat "$cg/memory.current"), peak $(cat "$cg/memory.peak" 2>/dev/null || echo unknown)"
say "memory events: $(tr '\n' ' ' <"$cg/memory.events")"
say "tasks: limit $(cat "$cg/pids.max"), now $(cat "$cg/pids.current"), peak $(cat "$cg/pids.peak" 2>/dev/null || echo unknown)"
say "the service: $(systemctl is-active "$svc"), process $(systemctl show -p MainPID --value "$svc") (was $pid), restarts $(systemctl show -p NRestarts --value "$svc")"
[ "$(systemctl show -p MainPID --value "$svc")" = "$pid" ] || { say "FAILED: the service was restarted under the load"; exit 1; }
grep -q '^oom_kill 0$' "$cg/memory.events" || { say "FAILED: the service's memory ran out"; exit 1; }

say "stopping the service (the socket units stay)"
systemctl stop "$svc"
say "the service: $(systemctl is-active "$svc" || true); socket units: $(systemctl is-active "$hsock") $(systemctl is-active "$csock")"
for _ in 1 2 3 4 5 6 7 8 9 10; do
	[ "$(pg_sessions)" = "$pg0" ] && [ "$(maria_sessions)" = "$maria0" ] && break
	sleep 1
done
say "engine sessions after the stop: PostgreSQL $(pg_sessions), MariaDB $(maria_sessions)"
[ "$(pg_sessions)" = "$pg0" ] && [ "$(maria_sessions)" = "$maria0" ] || { say "FAILED: engine sessions outlived the stop"; exit 1; }
stat -c '%a %U:%G %n' "$rundir/http.sock" "$rundir/control.sock"
say "after the stop the sockets still listen, and a connection starts the service again, with no sign-in"
as $panel "$work/panelcheck" about -control "$rundir/control.sock"
as $panel "$work/panelcheck" gone -http "$rundir/http.sock" -binding-file "$work/panel/binding"
say "the service: $(systemctl is-active "$svc" || true), restarts by failure: $(systemctl show -p NRestarts --value "$svc")"

say "stopping the socket units: the service stops with them and the files go"
systemctl stop "$hsock" "$csock"
say "the service: $(systemctl is-active "$svc" || true); socket units: $(systemctl is-active "$hsock" || true) $(systemctl is-active "$csock" || true)"
for s in http control; do
	if [ -e "$rundir/$s.sock" ]; then say "FAILED: $rundir/$s.sock is left"; exit 1; fi
done
say "the socket files are gone"
if as $panel "$work/panelcheck" probe -socket "$rundir/control.sock" -kind control | grep -q ANSWERED; then
	say "FAILED: a stopped socket answered"; exit 1
fi

say "exposure as systemd rates it, and the checks it does not count as passed"
systemd-analyze security "$svc" --no-pager >"$work/security" 2>&1 || true
grep -E '^(✗|→)' "$work/security" || tail -n 3 "$work/security"
say "done"
