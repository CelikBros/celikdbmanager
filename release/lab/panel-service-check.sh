#!/bin/sh
# The real-system check of the panel mode's service units, run as root inside
# the lab machine (lab/setup-debian.sh prepared its engines):
#
#   panel-service-check.sh DIR [VARIANT]
#
# DIR holds the program built for the lab (celikdbmanager), panelcheck built
# for the lab (release/lab/panelcheck), and the three unit templates of
# release/systemd (celikdbmanager-panel.service, celikdbmanager-panel-http.socket,
# celikdbmanager-panel-control.socket).
#
# It installs the program and the units under names of its own (cdmtest_panel,
# so that nothing of a real installation is touched), filled in with two test
# accounts: cdmtest_ppanel, the panel's, and cdmtest_pother, a member of the
# panel's group whom only the program's peer check keeps out, and with a
# MariaDB database and account of its own (cdmtest_pcheck) granted as the
# panel grants a customer's, which the MariaDB sign-ins use. It starts the
# socket units, lets the first connection start the service, shows what the
# sandbox holds and that the program listens on nothing but the two sockets
# it was handed, tries both sockets from three accounts, registers sign-ins
# over the control socket and uses them through the HTTP socket against both
# engines over loopback TCP with a password (and the registrations the program
# refuses), points a sign-in at a listener of its own on an address of the
# machine that is not the loopback one (the unit refuses it: nothing arrives,
# and the answer is unreachable) and on the loopback one (it arrives), drives
# the largest answers from several sign-ins at once and says
# what the service's memory and tasks came to under the unit's limits, stops
# the service and shows what the sockets do then, stops the socket units, and
# removes everything it made, also when a step fails. It refuses to run where
# any of it already exists.
#
# VARIANT runs the program under the hosting panel's own unit settings, laid
# over ours as drop-ins (our templates stay as they are):
#
#   pids       PrivatePIDs=yes and ProtectControlGroups=strict: the program is
#              process 1 of a process namespace of its own and sees a cgroup
#              namespace, read-only; the handed sockets, a sign-in on both
#              engines, the collector's limit read from the unit's memory
#              limit, and a clean stop;
#   owned      the sockets owned by the panel's account, mode 0600, in a folder
#              of mode 0711 (the program is still a dynamic user, with
#              ProcSubset=pid): the panel's account is let in, another account
#              and a member of the panel's group are not;
#   unixonly   a server with MariaDB alone: RestrictAddressFamilies=AF_UNIX and
#              PrivateNetwork=yes; a sign-in over the engine's socket works,
#              and nothing over TCP is reachable;
#   memory     GOMAXPROCS=1, GOMEMLIMIT at 0.8 of MemoryMax=256M, the bound of
#              two large answers given on the command line, and eight large
#              answers attempted at once; the peak memory, the tasks at that
#              moment, and nothing killed.
set -eu

[ "$(id -u)" -eq 0 ] || { echo "run this as root inside the lab machine" >&2; exit 1; }
[ $# -eq 1 ] || [ $# -eq 2 ] || { echo "usage: panel-service-check.sh DIR [pids|owned|unixonly|memory]" >&2; exit 2; }
dir=$1
variant=${2:-}
case "$variant" in "" | pids | owned | unixonly | memory) ;; *) echo "unknown variant $variant" >&2; exit 2 ;; esac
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

for p in "$units/$svc" "$units/$hsock" "$units/$csock" "$units/$svc.d" "$units/$hsock.d" "$units/$csock.d" "$libdir" "$rundir"; do
	[ ! -e "$p" ] && [ ! -L "$p" ] || { echo "refused: $p exists" >&2; exit 1; }
done
for a in $panel $other; do
	if getent passwd $a >/dev/null || getent group $a >/dev/null; then echo "refused: the account $a exists" >&2; exit 1; fi
done
# The MariaDB database and account the sign-ins are made for (one name for
# both), asked of the server as its root over its socket.
maria=cdmtest_pcheck
maria_left() {
	mariadb --protocol=socket -N -e "SELECT CONCAT((SELECT COUNT(*) FROM mysql.global_priv WHERE User = '$maria'), ' ', (SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = '$maria'))"
}
left=$(maria_left) || { echo "refused: MariaDB cannot be asked as its root" >&2; exit 1; }
[ "$left" = "0 0" ] || { echo "refused: the MariaDB account or database $maria exists" >&2; exit 1; }

started=$(date +%s)
work=$(mktemp -d /tmp/cdmtest-panel-check.XXXXXX)
cleanup() {
	status=$?
	say "removing what this check made"
	if [ "$status" -ne 0 ]; then
		say "the service's journal of this run, its last lines:"
		journalctl -u "$svc" -u "$hsock" -u "$csock" -o short-monotonic --no-pager -n 40 --since "@$started" 2>&1 | sed 's/^/  /' || true
	fi
	systemctl stop "$hsock" "$csock" "$svc" 2>/dev/null || true
	for u in "$svc" "$hsock" "$csock"; do
		if systemctl is-active --quiet "$u"; then
			say "$u did not stop: killing it"
			systemctl kill --signal=KILL "$u" 2>/dev/null || true
			systemctl stop "$u" 2>/dev/null || true
		fi
	done
	rm -f "$units/$svc" "$units/$hsock" "$units/$csock"
	rm -rf "$units/$svc.d" "$units/$hsock.d" "$units/$csock.d"
	systemctl daemon-reload
	systemctl reset-failed "$svc" "$hsock" "$csock" 2>/dev/null || true
	rm -rf "$libdir" "$rundir" "$work"
	for a in $other $panel; do
		pkill -KILL -u "$a" 2>/dev/null || true
		userdel "$a" 2>/dev/null || true
		groupdel "$a" 2>/dev/null || true
	done
	for p in "$units/$svc" "$units/$hsock" "$units/$csock" "$units/$svc.d" "$units/$hsock.d" "$units/$csock.d" "$libdir" "$rundir" "$work"; do
		if [ -e "$p" ] || [ -L "$p" ]; then say "STILL THERE: $p"; status=1; else say "gone: $p"; fi
	done
	for a in $other $panel; do
		if getent passwd "$a" >/dev/null || getent group "$a" >/dev/null; then say "STILL THERE: the account $a"; status=1; else say "gone: the account $a"; fi
	done
	printf "DROP USER IF EXISTS '%s'@'%%';\nDROP DATABASE IF EXISTS \`%s\`;\n" "$maria" "$maria" | mariadb --protocol=socket 2>&1 | sed 's/^/  /' || true
	case "$(maria_left 2>/dev/null || echo unknown)" in
	"0 0") say "gone: the MariaDB account $maria"; say "gone: the MariaDB database $maria" ;;
	"0 "*) say "gone: the MariaDB account $maria"; say "STILL THERE: the MariaDB database $maria"; status=1 ;;
	*" 0") say "STILL THERE: the MariaDB account $maria"; say "gone: the MariaDB database $maria"; status=1 ;;
	*) say "STILL THERE: the MariaDB account and database $maria, or MariaDB could not be asked"; status=1 ;;
	esac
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

# The MariaDB sign-ins are made for an account of the check's own, which holds
# what a customer's account holds: its one grant names its database with "_"
# and "%" escaped by a backslash, as the panel grants ("GRANT", "Database
# Privileges": at that level "_" and "%" are wildcards). The lab's own test
# user would not do: its grant is a pattern, which a sign-in bound to a list
# of databases refuses. Its password is made here, passed to panelcheck in its
# environment only, and never printed.
maria_grant=$(printf '%s' "$maria" | sed 's/[_%]/\\&/g')
say "the MariaDB database and account $maria, granted on \`$maria_grant\`"
CDM_CHECK_MARIADB_PASSWORD=$(od -An -N18 -tx1 /dev/urandom | tr -d ' \n')
printf "CREATE DATABASE \`%s\`;\nCREATE USER '%s'@'%%' IDENTIFIED BY '%s';\nGRANT ALL PRIVILEGES ON \`%s\`.* TO '%s'@'%%';\n" \
	"$maria" "$maria" "$CDM_CHECK_MARIADB_PASSWORD" "$maria_grant" "$maria" | mariadb --protocol=socket
export CDM_CHECK_MARIADB_USER="$maria" CDM_CHECK_MARIADB_DATABASE="$maria" CDM_CHECK_MARIADB_PASSWORD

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
dropin() { install -d -m 0755 "$units/$1.d"; cat >"$units/$1.d/panel.conf"; chmod 0644 "$units/$1.d/panel.conf"; }
case "$variant" in
pids)
	dropin "$svc" <<-EOF
	[Service]
	PrivatePIDs=yes
	ProtectControlGroups=strict
	EOF
	;;
owned)
	for s in "$hsock" "$csock"; do
		dropin "$s" <<-EOF
		[Socket]
		SocketUser=$panel
		SocketGroup=$panel
		SocketMode=0600
		DirectoryMode=0711
		EOF
	done
	;;
unixonly)
	dropin "$svc" <<-EOF
	[Service]
	RestrictAddressFamilies=
	RestrictAddressFamilies=AF_UNIX
	PrivateNetwork=yes
	EOF
	;;
memory)
	dropin "$svc" <<-EOF
	[Service]
	Environment=GOMAXPROCS=1 GOMEMLIMIT=214748364
	ExecStart=
	ExecStart=$libdir/celikdbmanager -panel -panel-user $panel -large-answers 2
	EOF
	;;
esac
if [ -n "$variant" ]; then
	say "the panel's settings laid over ours ($variant):"
	for d in "$units/$svc.d" "$units/$hsock.d" "$units/$csock.d"; do
		[ -d "$d" ] && sed "s#^#  $(basename "$d")/: #" "$d/panel.conf"
	done
fi
systemctl daemon-reload
systemd-analyze verify "$units/$svc" "$units/$hsock" "$units/$csock" 2>&1 | grep -v '^$' || true

say "starting the socket units"
systemctl start "$hsock" "$csock"
say "socket units: $(systemctl is-active "$hsock") $(systemctl is-active "$csock"); the service: $(systemctl is-active "$svc" || true)"
stat -c '%a %U:%G %n' "$rundir" "$rundir/http.sock" "$rundir/control.sock"
want_sock="660 root:$panel" want_dir="755 root:root"
[ "$variant" = owned ] && want_sock="600 $panel:$panel" want_dir="711 root:root"
for s in http control; do
	got=$(stat -c '%a %U:%G' "$rundir/$s.sock")
	[ "$got" = "$want_sock" ] || { say "FAILED: $s.sock is $got, want $want_sock"; exit 1; }
done
got=$(stat -c '%a %U:%G' "$rundir")
[ "$got" = "$want_dir" ] || { say "FAILED: $rundir is $got, want $want_dir"; exit 1; }

say "the panel's account asks the control socket; the first connection starts the service"
as $panel "$work/panelcheck" about -control "$rundir/control.sock"
sleep 1
systemctl is-active "$svc"
pid=$(systemctl show -p MainPID --value "$svc")
say "the service runs as process $pid"
journalctl -u "$svc" -o cat --no-pager | tail -n 3

say "what the sandbox holds"
grep -E '^(Uid|Gid|NSpid|NoNewPrivs|Seccomp|CapPrm|CapEff|CapBnd|CapAmb):' "/proc/$pid/status"
cat "/proc/$pid/uid_map"
systemctl show -p User -p DynamicUser -p PrivateNetwork -p PrivateUsers -p RestrictAddressFamilies -p ProtectSystem \
	-p NoNewPrivileges -p MemoryDenyWriteExecute -p IPAddressDeny -p IPAddressAllow -p MemoryMax -p MemorySwapMax -p TasksMax \
	-p PrivatePIDs -p ProtectControlGroups -p ProcSubset -p Environment "$svc"
if [ "$variant" = pids ]; then
	# The program is process 1 of its own process namespace (NSpid's last
	# number), and took the two sockets by LISTEN_PID, which the service
	# manager set to its id there (systemd.exec(5), PrivatePIDs=).
	nspid=$(awk '/^NSpid:/ { print $NF }' "/proc/$pid/status")
	[ "$nspid" = 1 ] || { say "FAILED: the program is process $nspid of its namespace, not 1"; exit 1; }
	journalctl -u "$svc" -o cat --no-pager | grep -q 'handed over by the service manager.*handed over by the service manager' ||
		{ say "FAILED: the program did not say both sockets were handed over"; exit 1; }
	say "the program is process 1 of its namespace and took both sockets handed over"
fi
bounds=$(journalctl -u "$svc" -o cat --no-pager | grep '^bounds:' | tail -n 1)
say "the program's bounds: $bounds"
case "$bounds" in
# Three quarters of the unit's 256 MiB, or the environment's 0.8 of it.
*"collector's soft memory limit 192 MiB") [ "$variant" != memory ] || { say "FAILED: GOMEMLIMIT of the environment was not kept"; exit 1; } ;;
*"collector's soft memory limit 204 MiB") [ "$variant" = memory ] || { say "FAILED: the collector's limit was not read from the unit's memory limit"; exit 1; } ;;
*) say "FAILED: the bounds line"; exit 1 ;;
esac
if [ "$variant" = memory ]; then
	case "$bounds" in *"1 threads running Go code"*) ;; *) say "FAILED: GOMAXPROCS=1 was not kept"; exit 1 ;; esac
fi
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
		case "$variant:$who:$got" in
		*:$panel:"ANSWERED HTTP/1.1 200"*) ;;
		*:root:RESET | *:root:EPIPE) ;;
		# A socket of the panel's account, mode 0600: the system refuses
		# the connection before the program sees it (unix(7)).
		owned:$other:"CONNECT "*"permission denied") ;;
		owned:*) say "FAILED: $who on the $s socket"; exit 1 ;;
		*:$other:RESET | *:$other:EPIPE) ;;
		*) say "FAILED: $who on the $s socket"; exit 1 ;;
		esac
	done
done

# The users the sign-ins are made for (panelcheck's flow): PostgreSQL's plain
# user, and the check's own MariaDB account.
pg_sessions() {
	runuser -u postgres -- psql -X -p "$CDM_LAB_PG_PORT" -qAt -c "SELECT count(*) FROM pg_stat_activity WHERE usename = '$CDM_LAB_PLAIN_USER'"
}
maria_sessions() {
	mariadb --protocol=socket -N -e "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '$maria'"
}
pg0=$(pg_sessions)
maria0=$(maria_sessions)
if [ "$variant" = unixonly ]; then
	say "a server with MariaDB alone: a sign-in over the engine's socket"
	as $panel "$work/panelcheck" socketflow -control "$rundir/control.sock" -http "$rundir/http.sock"
	say "and nothing over TCP, not even the machine's own loopback"
	for target in "127.0.0.1:$CDM_LAB_MARIADB_PORT" "127.0.0.1:$CDM_LAB_PG_PORT"; do
		reached=$(as $panel "$work/panelcheck" reach -control "$rundir/control.sock" -addr "$target") || { say "$reached"; exit 1; }
		say "a registration whose server is $target: $reached"
		case "$reached" in "reach: 502 unreachable:"*) ;; *) say "FAILED: TCP was reachable, or not answered as unreachable"; exit 1 ;; esac
	done
else
	say "sign-ins through the two sockets, to both engines over loopback TCP with a password"
	as $panel "$work/panelcheck" flow -control "$rundir/control.sock" -http "$rundir/http.sock" -binding-file "$work/panel/binding"
	pg1=$(pg_sessions)
	maria1=$(maria_sessions)
	say "engine sessions of the sign-ins' users: PostgreSQL $pg0 -> $pg1, MariaDB $maria0 -> $maria1"
	[ "$pg1" -gt "$pg0" ] && [ "$maria1" -gt "$maria0" ] || { say "FAILED: the sign-ins have no engine sessions"; exit 1; }
fi

if [ -z "$variant" ]; then
say "the unit lets the service reach the machine's own loopback address only"
far_ip=$(ip -4 -o addr show scope global | awk '{ split($4, a, "/"); print a[1]; exit }')
[ -n "$far_ip" ] || { say "FAILED: the lab machine has no address beside the loopback one"; exit 1; }
for case in far near; do
	if [ $case = far ]; then ip_=$far_ip; else ip_=127.0.0.1; fi
	rm -f "$work/listen.addr"
	"$work/panelcheck" listen -addr "$ip_:0" -addr-file "$work/listen.addr" -for 20s >"$work/listen.out" &
	listener=$!
	for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$work/listen.addr" ] && break; sleep 0.5; done
	[ -s "$work/listen.addr" ] || { say "FAILED: the check's listener on $ip_ did not start"; exit 1; }
	reached=$(as $panel "$work/panelcheck" reach -control "$rundir/control.sock" -addr "$(cat "$work/listen.addr")") ||
		{ say "$reached"; exit 1; }
	wait $listener
	heard=$(cat "$work/listen.out")
	say "a registration whose server is the check's listener on $ip_: $reached; the listener: $heard"
	# The unit drops what goes to the far address (IPAddressDeny=, no
	# answer comes back), so the sign-in ends at whichever bound passes
	# first, both ten seconds: the driver's on connecting (unreachable) or
	# the registration's (SignInWait, time_limit). Nothing arriving is the
	# proof.
	case "$case:$reached:$heard" in
	"far:reach: 502 unreachable:"*": 0 connections") ;;
	"far:reach: 504 time_limit:"*": 0 connections") ;;
	far:*) say "FAILED: an address that is not the loopback one was reached, or not answered as unreachable"; exit 1 ;;
	near:*": 0 connections") say "FAILED: the loopback listener heard nothing"; exit 1 ;;
	esac
done
fi

if [ -z "$variant" ] || [ "$variant" = memory ]; then
signins=${CDM_LOAD_SIGNINS:-5} rounds=${CDM_LOAD_ROUNDS:-3}
[ "$variant" = memory ] && signins=8 rounds=1
say "the largest answers from $signins sign-ins at once, under the unit's limits"
cg="/sys/fs/cgroup$(systemctl show -p ControlGroup --value "$svc")"
# The memory and the tasks, sampled every tenth of a second: the most memory,
# and the tasks at that moment.
(
	most=0 tasks=0
	while [ ! -e "$work/load.done" ]; do
		m=$(cat "$cg/memory.current") p=$(cat "$cg/pids.current")
		if [ "$m" -gt "$most" ]; then most=$m tasks=$p; fi
		echo "$most $tasks" >"$work/load.sample"
		sleep 0.1
	done
) &
sampler=$!
as $panel "$work/panelcheck" load -control "$rundir/control.sock" -http "$rundir/http.sock" -signins "$signins" -rounds "$rounds"
touch "$work/load.done"
wait $sampler
read -r most tasks <"$work/load.sample"
say "sampled: the most memory $((most >> 20)) MiB ($most bytes), with $tasks tasks at that moment"
say "memory: limit $(cat "$cg/memory.max"), swap limit $(cat "$cg/memory.swap.max"), now $(cat "$cg/memory.current"), peak $(cat "$cg/memory.peak" 2>/dev/null || echo unknown)"
say "memory events: $(tr '\n' ' ' <"$cg/memory.events")"
say "tasks: limit $(cat "$cg/pids.max"), now $(cat "$cg/pids.current"), peak $(cat "$cg/pids.peak" 2>/dev/null || echo unknown)"
say "the service: $(systemctl is-active "$svc"), process $(systemctl show -p MainPID --value "$svc") (was $pid), restarts $(systemctl show -p NRestarts --value "$svc")"
[ "$(systemctl show -p MainPID --value "$svc")" = "$pid" ] || { say "FAILED: the service was restarted under the load"; exit 1; }
grep -q '^oom_kill 0$' "$cg/memory.events" || { say "FAILED: the service's memory ran out"; exit 1; }
fi

say "stopping the service (the socket units stay)"
stop_at=$(date +%s%N)
systemctl stop "$svc"
say "the service stopped in $(( ($(date +%s%N) - stop_at) / 1000000 )) ms: $(systemctl show -p Result -p ExecMainCode -p ExecMainStatus "$svc" | tr '
' ' ')"
say "the service: $(systemctl is-active "$svc" || true); socket units: $(systemctl is-active "$hsock") $(systemctl is-active "$csock")"
state=$(systemctl is-active "$svc" || true)
result=$(systemctl show -p Result --value "$svc")
if [ "$variant" = pids ] && [ "$state" = failed ] && [ "$result" = signal ]; then
	# Seen on the lab's systemd 257: with PrivatePIDs=yes a stop sends
	# SIGTERM and SIGKILL at once to a unit that is one process (a unit
	# with a second process is waited for; release/RELEASE.md says how
	# this was found), while a SIGTERM sent to its main process alone ends
	# it cleanly. The program cannot end its sign-ins itself then; the
	# kernel closes its connections, which the engine sessions' count
	# below shows.
	journalctl -u "$svc" -o cat --no-pager -n 6 --since "@$started" 2>&1 | grep -E 'SIG|Killing|signal' | sed 's/^/  /' || true
	say "under PrivatePIDs=yes the stop killed the program (Result=signal); a SIGTERM to its main process alone:"
	systemctl start "$hsock" "$csock"
	as $panel "$work/panelcheck" about -control "$rundir/control.sock" >/dev/null
	systemctl kill --kill-whom=main --signal=TERM "$svc"
	for _ in 1 2 3 4 5 6 7 8 9 10; do [ "$(systemctl is-active "$svc" || true)" != active ] && break; sleep 0.5; done
	say "  the service: $(systemctl is-active "$svc" || true), $(systemctl show -p Result -p ExecMainCode -p ExecMainStatus "$svc" | tr '
' ' ')"
	[ "$(systemctl show -p Result --value "$svc")" = success ] || { say "FAILED: SIGTERM did not end the program cleanly"; exit 1; }
elif [ "$state" != inactive ]; then
	journalctl -u "$svc" -o short-monotonic --no-pager -n 8 --since "@$started" 2>&1 | sed 's/^/  /' || true
	say "FAILED: the service did not stop cleanly"; exit 1
fi
for _ in 1 2 3 4 5 6 7 8 9 10; do
	[ "$(pg_sessions)" = "$pg0" ] && [ "$(maria_sessions)" = "$maria0" ] && break
	sleep 1
done
say "engine sessions after the stop: PostgreSQL $(pg_sessions), MariaDB $(maria_sessions)"
[ "$(pg_sessions)" = "$pg0" ] && [ "$(maria_sessions)" = "$maria0" ] || { say "FAILED: engine sessions outlived the stop"; exit 1; }
stat -c '%a %U:%G %n' "$rundir/http.sock" "$rundir/control.sock"
say "after the stop the sockets still listen, and a connection starts the service again, with no sign-in"
as $panel "$work/panelcheck" about -control "$rundir/control.sock"
[ "$variant" = unixonly ] || as $panel "$work/panelcheck" gone -http "$rundir/http.sock" -binding-file "$work/panel/binding"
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
