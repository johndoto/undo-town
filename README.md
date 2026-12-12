# Undo Town

A small pixel town that lives in a real Postgres database, with every change to it on record.

People move in, shops open and roofs get painted. Each of those is an ordinary SQL transaction. A
recorder written in Go listens to Postgres's own change feed and stores every committed insert,
update, delete and truncate in plain files. The page shows the town and lists what happened. That
includes anything you do yourself in `psql`.

This is work in progress. Undoing changes and rewinding the town aren't built yet.

## Run it

You need Docker. Then:

```
docker compose up
```

Open <http://127.0.0.1:8090>. The first start takes a little longer, because the recorder is built
from source.

Try some of these while you watch the page:

```
docker compose exec db psql -U town town
```

```sql
UPDATE buildings SET roof = 'gold';
DELETE FROM buildings;
TRUNCATE buildings CASCADE;
```

Add `?hour=21` to the address to see the town at night. Otherwise a day there lasts six minutes.

To stop, run `docker compose down`. The town and its history are still there next time. To start over
with a new town, run `docker compose down -v`, which deletes both.

## How a change gets on record

1. A transaction commits. Postgres writes it to its log, as it always does. With `wal_level=logical`
   the log has enough detail to read the changes back out.
2. Postgres turns the log into a feed of changes (`pgoutput`, the plugin that comes with it) and sends
   each transaction to the recorder after it has committed. No triggers or extra columns are needed.
   The recorder sets `REPLICA IDENTITY FULL` on the tables, so that the feed includes old values too.
3. The recorder appends the whole transaction to a file as one record with a checksum, and waits until
   the disk says it is safe.
4. Only then does it tell Postgres "I have everything up to here", and only then does the change show
   up on the page.

If the recorder dies between steps 3 and 4, Postgres sends the transaction again, and the recorder
skips it because it already has that log position. If it dies in the middle of step 3, the half-written
record fails its checksum, gets cut off on the next start, and is sent again.

See what's in the files, without the page or the database:

```
docker compose exec recorder undo-town history -last 10 -v
```

## Good to know

- **It isn't a backup system and isn't for production.** It's a demo for one viewer on one computer.
  There are no logins, and it only answers on 127.0.0.1.
- **Table shapes and names are fixed.** Postgres's change feed doesn't include changes such as a new
  column or `ALTER TABLE ... RENAME`. At the first change to a row after a table has a new shape, a new
  name or another schema, the recorder stops recording that table, and says so on the page and in its
  log. It doesn't start again by itself, even if you change the table back.
- **Dropping a table isn't noticed.** Postgres sends nothing about it, so the history goes on showing
  the rows the table had.
- **Some tables can't be recorded:** those without a primary key, and those with generated columns
  (Postgres 18 would refuse updates to them while they are published with old values). The first entry
  in the history names any that were left out. Tables created later aren't picked up.
- **If the recorder is away for long,** Postgres keeps at most 512 MB of log for it. After that the
  recorder takes a fresh copy of the tables and reports a gap in the history.

## Where things are

| Folder | What it does |
| --- | --- |
| `internal/recorder` | Follows the change feed and confirms what is on disk |
| `internal/history` | The files: records, checksums, snapshots, rebuilding the tables |
| `internal/describe` | Puts a transaction into a plain sentence |
| `internal/town` | The tables, the first inhabitants and the townsfolk |
| `internal/web` | The page, the live stream and `/metrics` for Prometheus |
| `tools/shot.mjs` | Takes pictures of the page with a headless browser |

## Settings

`TOWN_RATE` is the number of transactions per second in town. It is 1 unless you set it, for example
with `TOWN_RATE=200 docker compose up` (in PowerShell: `$env:TOWN_RATE=200; docker compose up`).

## Tests

The logic tests need only Go:

```
go test ./...
```

The tests against a real Postgres run in Docker, apart from the town. They restart the recorder over and
over while writers are busy and check that nothing is lost or stored twice:

```
docker compose -f compose.test.yaml run --rm test
docker compose -f compose.test.yaml down -v
```

Everything used here and its licence is listed in [CREDITS.md](CREDITS.md).
