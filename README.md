# Undo Town

A small pixel town that lives in a real Postgres database, with every change to it on record. Do
something terrible to it, and one click on **Undo** puts it right. Or drag the slider, and see the whole town as
it was at any earlier moment.

People move in, shops open and roofs get painted. Each of those is an ordinary SQL transaction. A
recorder written in Go listens to Postgres's own change feed and stores every committed insert,
update, delete and truncate in plain files. The page shows the town and lists what happened. That
includes anything you do yourself in `psql`, and all of it can be undone.

## Run it

You need Docker. Then:

```
docker compose up
```

Open <http://127.0.0.1:8090>. The first start takes a little longer, because the recorder is built
from source.

Press the big red button. It runs `DELETE FROM buildings;`, for real. Then press Undo, or Ctrl+Z.

It works just the same for mistakes made elsewhere, because the undo bar listens to the database and
not to the button. Try some of these while you watch the page:

```
docker compose exec db psql -U town town
```

```sql
UPDATE buildings SET roof = 'gold';
DELETE FROM buildings;
TRUNCATE buildings CASCADE;
```

The bar goes away after a while, but the list keeps an Undo button for every change. The small everyday
ones have it in their details.

### Look back

Drag the slider under the town. The whole town goes back to how it was, the list shows what had
happened by then, and the picture looks like an old film so that you can't mistake it for now. **Live**
brings you back. You are only looking: the real town carries on in the meantime.

- The low purple bars are everyday life. A red spike is something that somebody did, and a green one is
  an undo. Point at one to see what it was. Yellow marks a gap in the history, or a table that is no
  longer recorded.
- The buttons beside the slider go one change back or forward. So do the arrow keys when the slider has
  the focus. Page Up and Page Down take ten changes at a time, and Esc goes back to Live.
- If nothing was recorded for three minutes or more, for example because the town was switched off,
  that time is folded up into a narrow torn strip.

### What happened to this

Click anything in town: a house, a person, a tree. The list on the right turns into its story, newest
first, with the time of each change and the old and new values. Each change has its own **Undo**, which
takes back only what that change did to this one thing. If the change did more, the entry says so.

Click a time in the story to see the town just after that change. If the thing was different then, a
**Put it back as it was then** button shows what that would change today. While you look at the past, the
line under the slider also offers to put a whole table back as it was, with the number of rows that are
different now.

Both write to the live database, so the undo bar comes up and can take it back again. If something can't
come back safely, for example because a new house has been built on its plot since, it stays as it is and
the bar says why.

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

If the recorder dies between steps 3 and 4, Postgres still thinks the transaction is missing. On the next
start the recorder asks for the feed to go on after the last log position in its files, and skips anything
at or before it that comes again. If it dies in the middle of step 3, the half-written record fails its
checksum, gets cut off on the next start (the log says so), and is sent again. The
[crash test](#kill-it-and-measure-it) does both, many times over.

## How undo works

Undo takes back one transaction and keeps everything that happened since. It doesn't turn back the
clock for the whole town.

1. The history has the old and new values of every row that the transaction touched. That gives one step
   for each row: "it was this, and the transaction made it that". A `TRUNCATE` comes without its rows, so
   those are rebuilt from the history first.
2. Each row is locked and compared with how it is now. What is still as the mistake left it is put back.
   This goes column by column: somebody who lost their home and has since cheered up gets the home back
   and keeps the mood.
3. Newer changes win. If somebody found another home in the meantime, or built on the empty plot, that
   stays, and the bar says what was left alone and why.
4. All of it is ordinary SQL in one transaction. Rows that depend on each other are put back in an order
   that the foreign keys allow. Nothing is ever deleted if newer rows depend on it.

History is never rewritten. An undo is one more change at the end of it, so it can be undone as well. It
carries a note (`pg_logical_emit_message`) saying which record it undid. The townsfolk sign their
transactions in the same way, which is how the page knows that a new roof colour is ordinary life and not
a mistake of yours.

## How restoring works

**Finding everything that happened to one row** would mean reading the whole history, so each record
also gets 64 bits in the index in memory. Each row that the record touched sets one of them, chosen by a
hash of its table and primary key. A record whose bit isn't set can't have touched the row, which rules
out most records without reading the disk. The rest are read and checked. If a change gave the row
another key, the story follows it under its old key.

**Undoing one row of a change** works like undo, but with only the steps for that row. A house that was
torn down comes back with what went with it in the same transaction, such as its shop and the people who
lived there. Foreign keys tell which rows those are.

**Putting a row or a table back as it was** is blunter than undo: it replaces newer values on purpose.

1. Rebuild the table as it was just after the chosen record, as the slider does.
2. Lock the row, or the whole table (`LOCK TABLE ... IN SHARE ROW EXCLUSIVE MODE`), so nothing slips in
   between, and read how it is now.
3. Work out the differences: rows to take away, rows to change, rows to put back. A table restore also
   takes away rows that were added since, unless newer rows depend on them.
4. Write those in one transaction, in an order the foreign keys allow. What the database refuses, such as
   two houses on one plot, is left out and reported.

Like an undo, a restore carries a note that says what it was, so it shows up in the history, gets a green
mark on the slider, and can be undone.

## How rewinding works

The history has two kinds of files. Segments hold every transaction in order. Snapshots hold the
contents of all tables at one point, and a new one is made after every 2,000 changes (less often if the
tables are big). To see the town at 14:05:

1. **Find the moment.** The recorder keeps a small index in memory with the time and place of every
   record. A binary search finds the last transaction that had committed by 14:05.
2. **Load the nearest snapshot before it.**
3. **Replay the changes since,** up to that transaction. The tables are now as they were.

```
 snapshot                                snapshot
    |                                       |
----S---c---c---c---c---c---c---c---c---c---S---c---c---c---> log
    |                   |
    load this, replay these 5, and here is 14:05
```

Snapshots alone would only know a few moments, and changes alone would mean starting from the very
beginning each time. Together, any moment is at most a few thousand changes away.

The order of the log decides, and not the clock. Two transactions that commit at almost the same time
can carry times that are the other way round. Then both count from the later of the two times, so that
the slider never shows a town that didn't exist.

None of this goes near the live database. The past is built in the recorder's memory from its own files
and thrown away once the page has it. There is a test for the promise itself: while four writers
are busy, it copies the real tables at 60 moments. Afterwards it looks up each moment by its time,
rebuilds it, and compares every value of every row (`TestPastMomentsMatchTheRealTables`).

Daylight, smoke and where people walk aren't in the database. The page makes those up, also for the past.

## Look inside

See what's in the files, without the page or the database:

```
docker compose exec recorder undo-town history -last 10 -v
```

## Kill it, and measure it

Two commands put the promises to the test. Each starts with a fresh database of its own, apart from the
town, and saves what it found in [`bench/results`](bench/results), as Markdown and as JSON:

```
docker compose -f compose.bench.yaml run --rm crash
docker compose -f compose.bench.yaml run --rm measure
docker compose -f compose.bench.yaml down -v
```

**`crash`** starts the real recorder program and, while eight connections write to a town as fast as they
can, kills it with `SIGKILL` at random moments for two minutes (`CRASH_FOR=5m` for longer), starting it again
each time. Some kills land while it is still starting up. A kill seldom lands in the middle of a write, so
after every third one the test does what that would leave behind: it appends the first part of a record to
the end of the newest file. Every transaction carries a label of its own (`pg_logical_emit_message`), so
afterwards the test looks for each committed one in the history. It must be there exactly once, with every
row it changed, in log order, and the last moment in the history must equal the real tables, value for value.
The command fails if anything is off. To check the check, it was also run once against a recorder with its
repeat-skipping taken out, and that run failed straight away.

From the latest run ([crash.md](bench/results/crash.md)):

| | |
| --- | ---: |
| Kills | 75, of which 12 while starting up |
| Half-written records left behind, and cut off on the next start | 25 of 25 |
| Transactions committed during the kills | 700,949 (3,561,612 rows) |
| Found in the history | 700,949: none lost, none stored twice, none out of order, no gaps |

**`measure`** runs the recorder inside the program, with the same settings as the real one, writes town life
at two steady rates and then as fast as eight connections can until a million changes are recorded, and times
everything on the way. From the latest run ([measure.md](bench/results/measure.md)):

| | |
| --- | ---: |
| Changes per second, as fast as the writers could go | 30,591 (5,970 transactions/s), and the recorder kept up |
| Commit-to-capture delay at 100 transactions/s: p50, p99 | 2.9 ms, 99 ms |
| Commit-to-capture delay at full speed: p50, p99 | 13 ms, 26 ms |
| Rewind to a random moment, the slowest 1% (p99), whole answer over HTTP | 11 ms |
| Disk per million changes, segments and snapshots | 77 MB |
| Opening a history of a million changes, every checksum checked | 423 ms |

Both ran on Docker on a Windows desktop PC, with the writers, the recorder and Postgres on the same machine.
The figures move by a fair bit from run to run, so take them as an order of size.

What the numbers say:

- **Delay** counts from the commit time Postgres gives a transaction until it is synced on the recorder's disk.
  Postgres only sends a transaction once its own log is on disk, so the slow end mostly is Postgres's own flush:
  at 100 transactions a second its COMMIT took up to 50 ms at p99 by itself. At full speed the median is higher
  because the recorder lets a batch build up for up to 20 ms, so that many transactions share one disk flush.
- **Rewinding** stays fast because no moment is more than a few thousand changes from a snapshot. The price is
  disk: the snapshots are 22 MB of the 77.
- **A change** is one row: a transaction that repaints a street is several. Because of `REPLICA IDENTITY FULL`, an
  update arrives with the whole row before and after. The files keep the row before in full, and of the row after
  only the columns that are different.

## Good to know

- **It isn't a backup system and isn't for production.** It's a demo for one viewer on one computer.
  There are no logins, and it only answers on 127.0.0.1.
- **Table shapes and names are fixed.** Postgres's change feed doesn't include changes such as a new
  column or `ALTER TABLE ... RENAME`. At the first change to a row after a table has a new shape, a new
  name or another schema, the recorder stops recording that table, and says so on the page and in its
  log. It doesn't start again by itself, even if you change the table back.
- **Undo needs the table as it was.** Undo and restore leave a table alone if it was dropped, renamed, given other
  columns or is no longer recorded, and says so.
- **Putting back replaces newer values.** Undo keeps what changed since, but putting a row or a table
  back as it was doesn't, because that is what it is for. The newer values stay in the history, and the
  restore can be undone.
- **Undo goes by values.** A row that was changed and then changed back to the same value looks untouched,
  so it is put back too.
- **Writing the same values again isn't a change.** Postgres sends an `UPDATE` for every row it wrote, also
  if nothing in it is different. Those are kept and listed ("Saved 40 buildings again, with no
  difference"), but there is nothing to undo, so the undo bar stays with what happened before.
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
| `internal/history` | The files: records, checksums, snapshots, finding a moment and rebuilding it |
| `internal/undo` | Takes back one transaction and keeps what came after it, and puts back a row or a table |
| `internal/describe` | Puts a transaction into a plain sentence |
| `internal/town` | The tables, the first inhabitants, the townsfolk and the disasters |
| `internal/web` | The page, the live stream and `/metrics` for Prometheus |
| `cmd/bench`, `internal/bench` | The crash test and the measurements (see above), with a town-like load |
| `bench/results` | What they found the last time they ran |
| `tools/shot.mjs` | Takes pictures of the page with a headless browser |

## Settings

`TOWN_RATE` is the number of transactions per second in town. It is 1 unless you set it, for example
with `TOWN_RATE=200 docker compose up` (in PowerShell: `$env:TOWN_RATE=200; docker compose up`).

## Tests

The logic tests need only Go:

```
go test ./...
```

The undo bar and the slider have a few tests of their own, which need Node 22 or newer and no browser:

```
node --test "internal/web/*_test.mjs"
```

The tests against a real Postgres run in Docker, apart from the town. They restart the recorder over and
over while writers are busy and check that nothing is lost or stored twice. They compare rebuilt moments
with what the real tables held at the time. And they undo every disaster, compare all rows with how they
were, and do it again in a town that is much too busy:

```
docker compose -f compose.test.yaml run --rm test
docker compose -f compose.test.yaml down -v
```

The crash test and the measurements are described in [Kill it, and measure it](#kill-it-and-measure-it).

Everything used here and its licence is listed in [CREDITS.md](CREDITS.md).
