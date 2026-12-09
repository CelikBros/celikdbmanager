#!/usr/bin/env bash
# Prepares a disposable Ubuntu 24.04 machine with real engines for the
# conformance suite, beside the Debian machine of lab/setup-debian.sh, so that
# the drivers are proven on more versions:
#
#   PostgreSQL 16   from Ubuntu's own packages,             port 55416
#   PostgreSQL 18   from PostgreSQL's own repository,       port 55418
#   MariaDB 10.11   from Ubuntu's own packages,             port 53310
#
# Each engine has a port of its own that the Debian machine does not use:
# machines under WSL share one network. Each has the same two test users as
# the Debian machine, with the same rights. Run it as root inside the machine.
# It can be run again: it changes nothing that is already in place.
#
# The users' passwords are made on the machine and stay on it, in two settings
# files: /root/celikdbmanager-lab.env (PostgreSQL 16 with MariaDB 10.11) and
# /root/celikdbmanager-lab-pg18.env (PostgreSQL 18 with the same MariaDB).
# lab/conformance.sh and lab/panelway.sh take the machine from CDM_LAB and the
# settings file from CDM_LAB_ENV. Nothing here is fit for a real server.
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
	echo "Run this as root inside the lab machine." >&2
	exit 1
fi
. /etc/os-release
if [ "${ID:-}" != "ubuntu" ] || [ "${VERSION_CODENAME:-}" != "noble" ]; then
	echo "This script is for Ubuntu 24.04 (noble); this is ${PRETTY_NAME:-unknown}." >&2
	exit 1
fi

PG_OWN=16
PG_OWN_PORT=55416
PG_REPO=18
PG_REPO_PORT=55418
MARIADB_PORT=53310
ENV_FILE=/root/celikdbmanager-lab.env
ENV_FILE_PG18=/root/celikdbmanager-lab-pg18.env

export DEBIAN_FRONTEND=noninteractive

# The clusters are made below on the lab's own ports. Without this the
# packages would make a cluster on the engine's usual port at installation,
# which may belong to another machine of the shared network
# (createcluster.conf(5): create_main_cluster).
mkdir -p /etc/postgresql-common/createcluster.d
cat >/etc/postgresql-common/createcluster.d/celikdbmanager-lab.conf <<EOF
create_main_cluster = false
EOF
chmod 644 /etc/postgresql-common/createcluster.d/celikdbmanager-lab.conf

# MariaDB starts at installation: give it the lab's port and address before.
mkdir -p /etc/mysql/mariadb.conf.d
MARIADB_CNF=/etc/mysql/mariadb.conf.d/99-celikdbmanager-lab.cnf
MARIADB_TLS=/etc/mysql/celikdbmanager-lab-tls
cat >"$MARIADB_CNF" <<EOF
[mysqld]
port = $MARIADB_PORT
bind-address = 127.0.0.1
EOF
chmod 644 "$MARIADB_CNF"

apt-get update -q
apt-get install -y -q --no-install-recommends \
	postgresql-common "postgresql-$PG_OWN" "postgresql-client-$PG_OWN" \
	mariadb-server mariadb-client openssl ca-certificates

# --- PostgreSQL's own repository, for PostgreSQL 18 only --------------------
# Ubuntu's postgresql-common ships the script that adds the repository
# (/usr/share/postgresql-common/pgdg/apt.postgresql.org.sh). It writes one
# source for apt.postgresql.org under /etc/apt/sources.list.d/, signed by the
# repository's key that the same package ships under
# /usr/share/postgresql-common/pgdg/apt.postgresql.org.gpg; nothing is
# fetched to trust it.
#
# The pin keeps from Ubuntu every package Ubuntu has, except the few that
# PostgreSQL 18's packages require newer than Ubuntu's (apt_preferences(5);
# without the pin apt would take the repository's PostgreSQL 16 as well):
# PostgreSQL 18's server and client, the clusters' common tools
# (postgresql-18 depends on postgresql-common >= 275, Ubuntu has 257), and the
# client library of version 18 (postgresql-client-18 depends on libpq5 >= its
# own version, Ubuntu has 16). PostgreSQL 16's server and client stay Ubuntu's.
cat >/etc/apt/preferences.d/celikdbmanager-lab-pgdg <<EOF
Package: *
Pin: origin apt.postgresql.org
Pin-Priority: 100

Package: postgresql-$PG_REPO postgresql-client-$PG_REPO postgresql-common postgresql-client-common
Pin: origin apt.postgresql.org
Pin-Priority: 500

Package: libpq5
Pin: version $PG_REPO.*
Pin-Priority: 500
EOF
chmod 644 /etc/apt/preferences.d/celikdbmanager-lab-pgdg
if ! grep -rqs 'apt.postgresql.org' /etc/apt/sources.list.d/; then
	sh /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
fi
apt-get update -q
apt-get install -y -q --no-install-recommends "postgresql-$PG_REPO" "postgresql-client-$PG_REPO"

# --- The settings files -----------------------------------------------------
if [ ! -f "$ENV_FILE" ]; then
	(
		umask 077
		: >"$ENV_FILE"
	)
	{
		echo "CDM_LAB_PG_HOST=127.0.0.1"
		echo "CDM_LAB_PG_PORT=$PG_OWN_PORT"
		echo "CDM_LAB_PG_SOCKET=/var/run/postgresql"
		echo "CDM_LAB_MARIADB_HOST=127.0.0.1"
		echo "CDM_LAB_MARIADB_PORT=$MARIADB_PORT"
		echo "CDM_LAB_MARIADB_SOCKET=/run/mysqld/mysqld.sock"
		echo "CDM_LAB_USER=cdm_test"
		echo "CDM_LAB_PASSWORD=$(openssl rand -hex 16)"
		echo "CDM_LAB_PLAIN_USER=cdm_plain"
		echo "CDM_LAB_PLAIN_PASSWORD=$(openssl rand -hex 16)"
	} >"$ENV_FILE"
fi
chmod 600 "$ENV_FILE"
# The second file differs from the first in PostgreSQL's port only: the same
# users with the same passwords on every engine of the machine.
if [ ! -f "$ENV_FILE_PG18" ]; then
	(
		umask 077
		sed "s/^CDM_LAB_PG_PORT=.*/CDM_LAB_PG_PORT=$PG_REPO_PORT/" "$ENV_FILE" >"$ENV_FILE_PG18"
	)
fi
chmod 600 "$ENV_FILE_PG18"
# shellcheck disable=SC1090
. "$ENV_FILE"

# --- PostgreSQL -------------------------------------------------------------
pg_cluster() {
	local version="$1" port="$2"
	local etc="/etc/postgresql/$version/main"
	if [ ! -d "$etc" ]; then
		pg_createcluster --locale=C.UTF-8 "$version" main -p "$port"
	fi
	cat >"$etc/conf.d/celikdbmanager-lab.conf" <<EOF
port = $port
listen_addresses = 'localhost'
EOF
	chmod 644 "$etc/conf.d/celikdbmanager-lab.conf"

	# The test users sign in with their passwords over the socket as well;
	# Ubuntu's default there is the operating system's own user.
	local hba="$etc/pg_hba.conf"
	if ! grep -q 'celikdbmanager-lab' "$hba"; then
		local tmp
		tmp="$(mktemp)"
		{
			echo "# celikdbmanager-lab"
			echo "local all $CDM_LAB_USER,$CDM_LAB_PLAIN_USER scram-sha-256"
			cat "$hba"
		} >"$tmp"
		cat "$tmp" >"$hba"
		rm -f "$tmp"
	fi
	systemctl restart "postgresql@$version-main"

	runuser -u postgres -- psql -p "$port" -X -v ON_ERROR_STOP=1 -qAt <<EOF
DO \$\$
BEGIN
	IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '$CDM_LAB_USER') THEN
		CREATE ROLE $CDM_LAB_USER LOGIN CREATEDB;
	END IF;
	IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '$CDM_LAB_PLAIN_USER') THEN
		CREATE ROLE $CDM_LAB_PLAIN_USER LOGIN;
	END IF;
END
\$\$;
ALTER ROLE $CDM_LAB_USER PASSWORD '$CDM_LAB_PASSWORD';
ALTER ROLE $CDM_LAB_PLAIN_USER PASSWORD '$CDM_LAB_PLAIN_PASSWORD';
EOF
}
pg_cluster "$PG_OWN" "$PG_OWN_PORT"
pg_cluster "$PG_REPO" "$PG_REPO_PORT"

# --- MariaDB ----------------------------------------------------------------
# MariaDB 10.11 makes no certificate of its own (that came with 11.4, which
# the Debian machine has), so the suite's TLS runs need one: a certificate
# signed by nobody, as on the Debian machine, made here once
# ("Securing Connections for Client and Server").
if [ ! -f "$MARIADB_TLS/server-cert.pem" ]; then
	mkdir -p "$MARIADB_TLS"
	chmod 750 "$MARIADB_TLS"
	(
		umask 077
		openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=localhost" \
			-keyout "$MARIADB_TLS/server-key.pem" -out "$MARIADB_TLS/server-cert.pem" 2>/dev/null
	)
	chown -R root:mysql "$MARIADB_TLS"
	chmod 640 "$MARIADB_TLS/server-key.pem" "$MARIADB_TLS/server-cert.pem"
fi
cat >"$MARIADB_CNF" <<EOF
[mysqld]
port = $MARIADB_PORT
bind-address = 127.0.0.1
ssl_cert = $MARIADB_TLS/server-cert.pem
ssl_key = $MARIADB_TLS/server-key.pem
EOF
chmod 644 "$MARIADB_CNF"
systemctl restart mariadb

mariadb --protocol=socket <<EOF
CREATE USER IF NOT EXISTS '$CDM_LAB_USER'@'%' IDENTIFIED BY '$CDM_LAB_PASSWORD';
ALTER USER '$CDM_LAB_USER'@'%' IDENTIFIED BY '$CDM_LAB_PASSWORD';
GRANT ALL PRIVILEGES ON \`cdmtest\\_%\`.* TO '$CDM_LAB_USER'@'%';
CREATE USER IF NOT EXISTS '$CDM_LAB_PLAIN_USER'@'%' IDENTIFIED BY '$CDM_LAB_PLAIN_PASSWORD';
ALTER USER '$CDM_LAB_PLAIN_USER'@'%' IDENTIFIED BY '$CDM_LAB_PLAIN_PASSWORD';
FLUSH PRIVILEGES;
EOF

echo
echo "Lab engines:"
for port in "$PG_OWN_PORT" "$PG_REPO_PORT"; do
	runuser -u postgres -- psql -p "$port" -X -qAt -c 'SHOW server_version'
done
mariadb --protocol=socket -N -e 'SELECT VERSION()'
