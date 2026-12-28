# Database

The bot stores its data in a SQLite database, in a single file on disk. There is
no database server to run, no credentials to manage and no separate container
in the deployment.

## Where the file lives

`DB_PATH` names the file. The directory holding it is created if it does not
exist.

```bash
DB_PATH=/data/pen-bot.db
```

When `DB_PATH` is unset, the file name comes from `DB_BOT_INSTANCE_ID`, which
exists so that several instances can share one directory without seeing each
other's data:

```bash
DB_BOT_INSTANCE_ID=pen-bot-1   # writes data/pen-bot-pen-bot-1.db
```

Use up to 236 ASCII letters, digits, hyphens or underscores. An unset or
empty ID selects `data/pen-bot-default.db`. On case-insensitive filesystems,
choose IDs that differ by more than case.

**Upgrading:** Older versions dropped unsupported characters. For example,
`a/b` and `ab` both selected `data/pen-bot-ab.db`. If no characters remained,
the bot used `data/pen-bot-default.db`. Check which file contains your data
and set `DB_PATH` to that file before upgrading. If instances shared a file,
verify its contents before assigning it to one of them.

With an invalid ID and no `DB_PATH`, the bot logs an error and runs without
a database. It does not rename files or create a replacement database.

## The container

The image sets `DB_PATH=/data/pen-bot.db`, and the compose file mounts a
volume there:

```yaml
services:
  app:
    volumes:
      - bot_data:/data
```

The image creates `/data` owned by the unprivileged user the container runs as.
Docker seeds a fresh named volume with the ownership of the directory it
covers, so the volume is writable without any manual permission fixing.

## The schema

Three tables hold the bot's data, plus one that records which migrations have
run.

`guilds`
: One row per guild, holding the guild's settings as a JSON document.

`users`
: One row per user per guild, holding the user's profile as a JSON document.

`moderation_logs`
: One row per moderation action, with the moderator, the target, the action
  and the reason.

`schema_migrations`
: One row per applied migration, recording the file name and when it ran.

Timestamps are stored as Unix milliseconds in an `INTEGER` column, declared
`DATETIME`. Read them by selecting them into a `time.Time`; the driver converts
them.

The driver converts a timestamp only when the column it came from is declared
`DATE`, `DATETIME` or `TIMESTAMP`. An aggregate over such a column, such as
`MAX(created_at)`, has no declared type and comes back as an integer, so
scanning it into a `time.Time` fails. Select the column itself instead.

## Migrations

Migrations are files in `internal/db/migrations/`, named `NNN_name.sql`. The
running bot applies them in the background after it starts serving commands, so
a deployment needs no separate migration step. Each file runs in one
transaction, and its name is recorded in `schema_migrations` so it is not
applied twice. A command used before the database is ready sees `nil` from
`db.GlobalDB()`; callers handle that rather than assuming a live handle.

When instances share a file, SQLite serialises their writes. Each instance
checks the migration version again after acquiring the write lock with
`BEGIN IMMEDIATE`. If the migration fails, SQLite rolls back both the schema
changes and the version record. The next start can retry the same file.

A migration must be plain DDL. The driver receives the whole file in one
call, so a semicolon inside a string literal is safe.

The name of the file is what records it as applied. Editing a file that a
database has already run changes nothing for that database: it keeps the
schema it has. To change the schema of a database that is already in use, add a
new migration file rather than editing an old one.

## Backing up

The database is one file, but while the bot is running it also has a write-ahead
log beside it. Copying only the `.db` file would miss the most recent writes.

`/data` is a path inside the container, and the image has no SQLite client.
`docker compose cp` copies the files out without needing a shell in the
container. Run these commands on the host, from the directory holding
`compose.yaml`.

Stop the bot, copy the whole directory out, and start it again:

```bash
docker compose stop app
docker compose cp app:/data ./pen-bot-data
docker compose start app
```

Stopping first lets SQLite checkpoint the write-ahead log, so
`./pen-bot-data/pen-bot.db` is a complete snapshot on its own.

Copying a running database is not a consistent backup: the write-ahead log can
change while it is being read. A snapshot taken without stopping the bot needs
`VACUUM INTO` against the live file, which requires a SQLite client with access
to the volume. The image has no such client, so the stop-and-copy path above is
the one that works everywhere.

Restore by stopping the bot and copying the snapshot back over the file it
reads:

```bash
docker compose stop app
docker compose cp backup-2026-11-10.db app:/data/pen-bot.db
docker compose start app
```

Use a snapshot taken while the bot was stopped, so there are no outstanding
writes to replay. The bot applies any pending migrations on the next start.

## Inspecting the data

The image has no SQLite client, so copy the directory out as above and open the
file on the host. The `sqlite3` command line tool is enough for most questions:

```bash
sqlite3 ./pen-bot-data/pen-bot.db ".tables"
sqlite3 ./pen-bot-data/pen-bot.db "SELECT * FROM moderation_logs ORDER BY created_at DESC LIMIT 10;"
```

Do not write to a copy the running bot is still using: the two would contend
for the same lock, and the copy would not reflect the bot's writes.

## Concurrency

SQLite allows one writer at a time. The bot runs with the write-ahead log
enabled, a busy timeout, and a small connection pool, which is enough for the
traffic one guild produces. Writes are serialised no matter how large the pool
is, so raising the pool size will not make them faster.
