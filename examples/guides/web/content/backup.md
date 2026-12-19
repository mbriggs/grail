# Restore a SQLite shop

Take a snapshot while the shop is running. Start a separate copy and prove that it reflects the inventory at the time of the backup.

## Pick a recovery point {#snapshot}

Use the [SQLite shop](/guides/getting-started) with the default database path. Open the product page and note the current count. Keep the server running. In a second terminal, open the same shop directory. Use a new, private directory outside the project on a filesystem that supports hard links.

```bash
mkdir -m 700 ../shop-recovery
bin/grail db:backup ../shop-recovery/snapshot.sqlite3
```

The command reads the committed contents of the main database, including changes in the write-ahead log. It refuses to overwrite a database or reuse a path with existing SQLite companion files. If the destination already exists, choose a fresh path. Allow space for the snapshot and for writes that arrive while it runs.

In the original shop, change the product count and save. Stop the server. Leave the snapshot untouched so you can repeat the exercise.

## Start a separate copy {#restore}

From the same shop directory, make a working copy under a new name. Start only the web server. Leave workers stopped so they cannot deliver queued messages a second time.

```bash
bin/grail db:backup --sqlite ../shop-recovery/snapshot.sqlite3 ../shop-recovery/restored.sqlite3
export GRAIL_SQLITE_PATH="$PWD/../shop-recovery/restored.sqlite3"
bin/grail server
```

Open [the product list](http://127.0.0.1:3000/products). The original count should be back. An account created before the snapshot should still work. If you get a pending migration error, check that the application revision matches the snapshot before migrating the working copy.

Stop the server. In the same terminal, switch back to the development database.

```bash
unset GRAIL_SQLITE_PATH
bin/grail server
```

Open the same product again. You should see the later count.

## Recover the rest of the application {#external-data}

The [private portrait](/guides/portrait) lives on disk. Its database row contains a key. This exercise uses the original shop directory, so a working portrait here cannot prove that a clean machine has the file. Back up the private directory separately and verify every referenced file on an isolated restore. Keep cleanup from removing files still needed by retained snapshots.

The database can also contain sessions and unfinished jobs. Keep backups private. Before restarting workers, reconcile queued jobs against effects already accepted by external providers. Record the restore time and the newest recovered write. Compare both with the downtime and data loss your shop can tolerate.
