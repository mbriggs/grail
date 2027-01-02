# Upgrade Grail

Move an application to a newer version of Grail, and find out beforehand what would break.

Three things change with a version: the library that your code calls, the code that Grail generates for you, and sometimes a table that it keeps its own data in.

## See which version you have {#version}

Ask Go, in the application’s folder.

```bash
go list -m github.com/mbriggs/grail
```

An arrow `=>` with a folder behind it means that you use a checkout on your disk. Then the commit of that checkout is your version, and it changes as soon as you pull. The `grail` command always comes from the same version as the library.

## Read what changed {#changes}

[What applications can do](https://github.com/mbriggs/grail/blob/main/docs/evolution.md) lists each feature, with what an earlier application has to change to get it. `git log` in a checkout has the rest.

## Upgrade in a branch {#upgrade}

Point `go.mod` at the new version, then run these.

```bash
go mod tidy
grail generate install job
grail db:migrate
grail db:generate
grail lint
go vet ./...
go test -count=1 ./...
```

`generate install` adds the migrations that you don’t have yet, and leaves the others alone. Run it for each part you installed, such as `job`, `cable` or `cache`. Nothing else tells you that one is missing.

Look at the changes with `git diff` before you commit. `grail lint` may have new rules, and each message says what to do.

## Know what changes by itself {#generated}

| Files | At an upgrade |
| --- | --- |
| `*.gen.go` | `db:generate` writes them again. Never edit them |
| Migrations | New ones are added. Old ones never change |
| Controllers, templates, tests, `main.go`, `cmd/worker` | Yours. Nothing touches them |

So an improvement to the scaffold doesn’t reach pages that you already have. To see what’s new, generate an application with the same name in an empty folder and compare the two.

```bash
grail new --sqlite --module example.com/blog /tmp/blog-new
diff -r /tmp/blog-new/web web
```

Take over what you like.

## Try it with real data {#rehearse}

Tests start with an empty database, and yours has years in it. [Restore a backup](/guides/backup#restore-sqlite) on your own machine and migrate that.

```bash
export GRAIL_SQLITE_PATH="$PWD/tmp/restored.sqlite3"
grail db:migrate
grail db:check
grail server
```

See how long the migration takes, and open the pages that matter most. Edit an old record and open an old file. Leave the worker off, or [it does yesterday’s jobs again](/guides/backup#worker).

## Put it online {#release}

[Release it](/guides/production#release) like any other change. For a moment, old and new programs run with the same database, so two things need care.

- **Jobs that are waiting.** The old version queued them, and the new one runs them. [Change a job](/guides/jobs#change) explains how to keep them working.
- **Going back.** The previous programs start on a migrated database, and work as long as the migrations only added something. Keep them until you’re sure.

Upgrade often. A small step is easy to read and easy to undo.
