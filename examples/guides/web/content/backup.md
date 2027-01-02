# Backups

Copy your data while the application runs, and bring it back when you need it.

A backup has three parts: the database, the files that people uploaded, and the settings with your secrets. Without the secrets, encrypted columns can’t be read and password links stop working.

## Copy a SQLite database {#sqlite}

`grail db:backup` makes a copy while the server and worker keep running. Name a file that doesn’t exist yet, in a folder that only you can read.

```bash
mkdir -m 700 -p backups
grail db:backup "backups/$(date +%F-%H%M%S).sqlite3"
```

The copy holds everything that was saved when it started. Don’t copy the file with `cp` while something uses it, since recent changes are in a second file next to it. The command never overwrites a file. It needs about as much free space as the database takes.

It copies the database in `GRAIL_SQLITE_PATH`, or the one for development if that’s not set. To copy another one, name it first.

```bash
grail db:backup --sqlite backups/old.sqlite3 tmp/restored.sqlite3
```

To keep the copies out of Git, add `backups` to `.gitignore`.

## Copy a PostgreSQL database {#postgresql}

Use `pg_dump`, which comes with PostgreSQL. It also works while the application runs. Its version must not be older than the server’s.

```bash
mkdir -m 700 -p backups
pg_dump --format=custom --file=backups/blog.dump "$DATABASE_URL"
```

`db/schema.sql` isn’t a backup. It describes the tables and has no rows in it. The dump doesn’t hold the server’s accounts and their passwords either, so write down how you created them.

Keep the password out of `DATABASE_URL` when you type such a command, because others on the machine can see it. Put it in `~/.pgpass` instead.

## Copy the files {#files}

Uploaded files aren’t in the database. It only has their names. Copy the database first and the folder after it, so that each file the copy names is there.

```bash
tar -czf "backups/covers-$(date +%F).tar.gz" -C "$COVERS_DIR" .
```

If a job deletes files that nobody uses, stop the worker in the meantime. If your files are in a bucket, turn on versions there. That protects you from a deletion by mistake, but not from losing the account.

## Do it every night {#schedule}

A backup that somebody has to remember won’t be there on the day you need it. Let the server do it. [Run it in production](/guides/production#backup) has the timer.

- Keep a copy on another machine, which fetches it. If the server can reach the copies, so can whoever breaks into it.
- Protect the copies like the database. They hold the same addresses and messages.
- Get an alert when the newest copy is older than a day.

You lose what was written after the last copy. If a day is too much, copy more often, or use a PostgreSQL host that can go back to any minute.

## Restore SQLite {#restore-sqlite}

Restore into a new file, and keep the damaged one. You may still find something in it. First try the copy on your own machine.

```bash
grail db:backup --sqlite backups/old.sqlite3 tmp/restored.sqlite3
GRAIL_SQLITE_PATH="$PWD/tmp/restored.sqlite3" grail server
```

A copy remembers where it came from. Grail refuses to start on one from production until you say what it’s for, so that nobody works on real data by mistake.

```bash
sqlite3 tmp/restored.sqlite3 "UPDATE grail_metadata SET value='development' WHERE key='environment'"
```

On the server, stop both services, put the path of the new file in `GRAIL_SQLITE_PATH`, and start the web server. Leave the label alone there. Before you start the worker, look at [what’s waiting](#worker).

## Restore PostgreSQL {#restore-postgresql}

Restore into a new, empty database. `db:create` doesn’t complain if it already exists, so check the name.

```bash
export DATABASE_URL=postgres:///blog_restored
grail db:create
pg_restore --single-transaction --no-owner --no-privileges --dbname="$DATABASE_URL" backups/blog.dump
grail db:check
grail server
```

With `--single-transaction`, you get all of it or nothing. `--no-owner` and `--no-privileges` give everything to the account you’re using now. If your server and worker use an account of their own, [give it its rights again](/guides/production#scale). `db:check` tells you whether the program and the database fit together.

Only restore a dump that you trust, because it can run any SQL.

## Look at the jobs before you start the worker {#worker}

The copy has the jobs that were waiting at that moment. Most of them have run since. Start a worker, and it sends yesterday’s mail again.

Pause the queues while the worker is stopped, and see what’s in them.

```bash
grail jobs:queues
grail jobs:pause domain-send-post
grail jobs:status domain-send-post
grail jobs:clear-ready domain-send-post
grail jobs:resume domain-send-post
```

`jobs:clear-ready` deletes the waiting jobs of one queue for good, so leave it out if some of them still have to run. It leaves those that are planned for later, which the status counts as `Scheduled`. On your own machine, just don’t start a worker.

## Practise it {#practise}

You only know that a backup works once you’ve restored one. Do it a few times a year, on a machine that has nothing else of yours on it.

1. Restore the database, the files and the settings.
2. Start the server, sign in, and open a page with a picture.
3. Look for the newest record. Its age is what you would have lost.
4. Write down how long it took, and what was missing.
