# A server as strict as production: TLS, passwords, durable writes, a language's sort order,
# a time zone that isn't UTC, and a pooler that hands each transaction to any connection.
set -eu
echo "$PASSWORD" > password
initdb -D db -U grail --auth-local=trust --auth-host=scram-sha-256 --pwfile=password -E UTF8 --locale=en_US.UTF-8 --locale-provider=icu --icu-locale=en-US
echo "host all all all scram-sha-256" >> db/pg_hba.conf
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost -addext subjectAltName=IP:127.0.0.1 -keyout db/server.key -out db/server.crt
echo "\"grail\" \"$PASSWORD\"" > users
cat > pool.ini <<POOL
[databases]
postgres = host=127.0.0.1 port=5432 dbname=postgres
[pgbouncer]
listen_addr = *
listen_port = 6432
unix_socket_dir = /tmp
auth_type = scram-sha-256
auth_file = /tmp/users
pool_mode = transaction
server_tls_sslmode = verify-full
server_tls_ca_file = /tmp/db/server.crt
default_pool_size = 2
POOL
pgbouncer -d pool.ini
exec postgres -D db -k /tmp -c listen_addresses='*' -c ssl=on -c fsync=on -c synchronous_commit=on -c autovacuum=on -c timezone=America/Toronto -c max_connections=250
