# Rehearse a PostgreSQL restore

Recover the product list in an empty database and see a write made after the backup stay behind in the original shop.

## Take a snapshot {#snapshot}

Use the [PostgreSQL shop](/guides/migrations#postgresql) immediately after generating products. Keep `DATABASE_URL` set to your local development database. Use local peer authentication or a PostgreSQL password file so the URLs below contain no passwords. Use matching PostgreSQL client tools.

Start the shop and add an **Enamel mug** with 3 units. If you already followed [your first delivery](/guides/getting-started#first-delivery), edit the existing mug back to 3. Stop the server.

```bash
bin/grail server
```

Grail’s `db/schema.sql` describes the structure. To recover rows as well, take a database dump. Use a fresh directory outside the project.

```bash
mkdir -m 700 ../pgshop-recovery
pg_dump --format=custom --file=../pgshop-recovery/shop.dump "$DATABASE_URL"
```

Start the original server again, change the count to 5 and stop it. Stay on the same application revision.

## Restore to a new database {#restore}

Open a second terminal in the same shop directory and choose an unused local database name. Check the destination carefully. The create command also succeeds if the database already exists. Restore only a trusted dump into an empty database. Keep workers stopped.

```bash
export DATABASE_URL=postgres:///pgshop_restore
bin/grail db:create
pg_restore --single-transaction --no-owner --no-privileges \
    --dbname="$DATABASE_URL" ../pgshop-recovery/shop.dump
bin/grail db:check
bin/grail server
```

Open the mug. You should see 3 units. Stop the server and run `bin/grail server` again from the original terminal. The original shop still has 5 units.

## Check what the rehearsal covers {#scope}

The migration check looks for pending files. Reading the mug also tests the restored data. This local rehearsal uses the restoring role and skips grants. A production recovery plan needs roles, privileges, installed extensions, [files outside the database](/guides/backup#external-data) and a way to recover writes after the snapshot if your loss budget requires it. Rehearse those in isolation before relying on the plan.
