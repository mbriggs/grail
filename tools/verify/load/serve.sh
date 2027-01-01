#!/bin/bash
# The whole server of a small app: the database, the web server and the worker, all within the
# limits of this container. Its data is on the disk, and every write that has to last does.
set -euo pipefail
cd /cache
[ "$(stat -f -c %T .)" != tmpfs ] || { echo "the data has to be on a disk"; exit 1; }
if [ "$ENGINE" = postgres ]; then
	initdb -D db -U grail -A trust -E UTF8 --locale=en_US.UTF-8 > /dev/null
	postgres -D db -k /tmp -c listen_addresses= &
	until pg_isready -q -h /tmp; do sleep 0.2; done
	for setting in fsync synchronous_commit full_page_writes autovacuum; do
		[ "$(psql -h /tmp -U grail postgres -XAtc "SHOW $setting")" = on ] || { echo "$setting is off"; exit 1; }
	done
	export DATABASE_URL="postgres://grail@/postgres?host=/tmp"
else
	export GRAIL_SQLITE_PATH=/cache/shop.sqlite3
fi
/shop/migrate
/shop/seed
if [ "$ENGINE" = postgres ]; then psql -h /tmp -U grail postgres -Xqc ANALYZE; fi
/shop/worker &
/shop/web &
wait -n
echo "a process stopped"
exit 1
