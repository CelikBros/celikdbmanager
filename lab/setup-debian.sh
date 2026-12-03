#!/usr/bin/env bash
# Prepares a disposable Debian machine with real engines for the conformance
# suite: PostgreSQL and MariaDB from Debian's own packages, each on a port of
# its own, with two test users. Run it as root inside the machine. It can be
# run again: it changes nothing that is already in place.
#
# The users' passwords are made on the machine and stay on it, in
# /root/celikdbmanager-lab.env. Nothing here is fit for a real server.
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
	echo "Run this as root inside the lab machine." >&2
	exit 1
fi

# Ports of this lab's own: machines under WSL share one network, so the
# engines' usual ports may belong to another project's lab.
PG_PORT=55432
MARIADB_PORT=53306
ENV_FILE=/root/celikdbmanager-lab.env

export DEBIAN_FRONTEND=noninteractive
apt-get update -q
apt-get install -y -q --no-install-recommends postgresql mariadb-server openssl ca-certificates

if [ ! -f "$ENV_FILE" ]; then
	(
		umask 077
		: >"$ENV_FILE"
	)
	{
		echo "CDM_LAB_PG_HOST=127.0.0.1"
		echo "CDM_LAB_PG_PORT=$PG_PORT"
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
# shellcheck disable=SC1090
. "$ENV_FILE"

# --- PostgreSQL -------------------------------------------------------------
PG_VERSION="$(pg_lsclusters -h | awk '$2 == "main" { print $1; exit }')"
PG_ETC="/etc/postgresql/$PG_VERSION/main"
cat >"$PG_ETC/conf.d/celikdbmanager-lab.conf" <<EOF
port = $PG_PORT
listen_addresses = 'localhost'
EOF
chmod 644 "$PG_ETC/conf.d/celikdbmanager-lab.conf"

# The test users sign in with their passwords over the socket as well; Debian's
# default there is the operating system's own user.
HBA="$PG_ETC/pg_hba.conf"
if ! grep -q 'celikdbmanager-lab' "$HBA"; then
	tmp="$(mktemp)"
	{
		echo "# celikdbmanager-lab"
		echo "local all $CDM_LAB_USER,$CDM_LAB_PLAIN_USER scram-sha-256"
		cat "$HBA"
	} >"$tmp"
	cat "$tmp" >"$HBA"
	rm -f "$tmp"
fi
systemctl restart "postgresql@$PG_VERSION-main"

pg() { runuser -u postgres -- psql -p "$PG_PORT" -v ON_ERROR_STOP=1 -qAt "$@"; }
pg <<EOF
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

# --- MariaDB ----------------------------------------------------------------
cat >/etc/mysql/mariadb.conf.d/99-celikdbmanager-lab.cnf <<EOF
[mysqld]
port = $MARIADB_PORT
bind-address = 127.0.0.1
EOF
chmod 644 /etc/mysql/mariadb.conf.d/99-celikdbmanager-lab.cnf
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
pg -c 'SHOW server_version'
mariadb --protocol=socket -N -e 'SELECT VERSION()'
