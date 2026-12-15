# Undo Town

A small pixel town that lives in a real Postgres database, with every change to it on record. Do
something terrible to it, and one click on **Undo** puts it right. Or drag the slider, and see the whole town as
it was at any earlier moment.

![The big red button runs DELETE FROM buildings and the whole town falls down. A bar slides in: "Deleted 39 buildings and 12 shops, 62 people lost their homes", with an Undo button. One click, and every house comes back.](docs/undo.gif)

*A real `DELETE FROM buildings;`, then one click on Undo. Whatever changed in the meantime is left alone, and if
anything did, the bar says what. This is the page itself, recorded in a headless browser by [`tools/clip.mjs`](tools/clip.mjs)
([sharper MP4](docs/undo.mp4)).*

People move in, shops open and roofs get painted. Each of those is an ordinary SQL transaction. A
recorder written in Go listens to Postgres's own change feed and stores every committed insert,
update, delete and truncate in plain files. The page shows the town and lists what happened. That
includes anything you do yourself in `psql`, and all of it can be undone.

**In this README:** [run it](#run-it) · [how the data flows](#how-the-data-flows) ·
[undo](#how-undo-works) · [restore](#how-restoring-works) · [rewind](#how-rewinding-works) ·
[pause](#how-pausing-works) · [the "how it works" page](#see-how-it-works) · [why these tools](#why-these-tools) ·
[one container](#the-town-in-one-container) · [public demo](#run-it-as-a-public-demo) · [kill it, and measure it](#kill-it-and-measure-it) ·
[try to break it](#try-to-break-it) · [good to know](#good-to-know) ·
[not done, or not checked](#not-done-or-not-checked)

## Run it

You need Docker. Then:

```
docker compose up
```

Open <http://127.0.0.1:8090>. The first start takes a little longer, because the recorder is built
from source.

Press the big red button. It runs `DELETE FROM buildings;`, for real. Then press Undo, or Ctrl+Z.

![Just after the red button: every house is gone, the people stand on empty plots, and a bar says "Deleted 39 buildings and 12 shops, 61 people lost their homes" beside an Undo button. The list on the right has the same entry, with its own Undo.](docs/oops.png)

If something else on your computer already uses port 8090, Compose stops with "port is already allocated".
Change the left-hand `8090` under `ports:` in `compose.yaml` to a free port, and open that one instead.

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

![The town a few seconds after the red button, seen through the slider: an old-film tint, the time in the corner, empty plots, and a red spike on the slider where it happened.](docs/rewind.png)

- The low purple bars are everyday life. A red spike is something that somebody did, and a green one is
  an undo. Point at one to see what it was. Yellow marks a gap in the history, or a table that is no
  longer recorded.
- The buttons beside the slider go one change back or forward. So do the arrow keys when the slider has
  the focus. Page Up and Page Down take ten changes at a time, and Esc goes back to Live.
- If nothing was recorded for three minutes or more, for example because the town was switched off,
  that time is folded up into a narrow torn strip.
- Blue stripes with a pause sign mark the time the townsfolk were paused (see below). Those keep their
  real width, unless the pause lasted more than an hour.

### Pause the townsfolk

**Pause the townsfolk**, at the top of the page, stops ordinary life: nobody moves house, no roofs get
painted, and the people in the streets stand still. It holds for every open page and after a reload or a
restart, until you press **Resume the townsfolk**. A sign over the town says since when.

Only the townsfolk stop. What you do yourself, with the buttons or in psql, still goes on record, gets the
undo bar and can be undone. That makes a quiet town handy for trying things out: the list shows only your
own changes. The slider shades each paused stretch.

![The townsfolk paused for 26 seconds: the button at the top says "Resume the townsfolk", a sign over the town says "Paused since 4:35:29 PM. Your own changes still go on record.", the counter shows 0.0 changes a second, and the pointer on the striped end of the slider says "Townsfolk paused, 26 seconds so far".](docs/paused.png)

### What happened to this

Click anything in town: a house, a person, a tree. The list on the right turns into its story, newest
first, with the time of each change and the old and new values. Each change has its own **Undo**, which
takes back only what that change did to this one thing. If the change did more, the entry says so.

![A house's story beside the town: a portrait of 8 Willow Lane, a cottage nobody lives in, then "Put back", "Tore down" (marked Undone) and "Put back" again, each with its time and the old and new values, and an Undo button on the newest.](docs/story.png)

Click a time in the story to see the town just after that change. If the thing was different then, a
**Put it back as it was then** button shows what that would change today. While you look at the past, the
line under the slider also offers to put a whole table back as it was, with the number of rows that are
different now.

Both write to the live database, so the undo bar comes up and can take it back again. If something can't
come back safely, for example because a new house has been built on its plot since, it stays as it is and
the bar says why.

Add `?hour=23` to the address to see the town at night. Otherwise a day there lasts six minutes.

![The same town at night, with lit windows and street lamps.](docs/night.png)

### See how it works

**How it works**, at the top of the town page, opens a second page (`/architecture`) that draws the parts as
signs on a patch of the town's grass, in the order a change meets them on its way to you: the web page, the Go
recorder (its live stream, history files and change feed, and beside them rewind and undo), and Postgres. The
townsfolk and you, the two that write to Postgres, stand on the far side. Each sign says in a line or two what
that part does and why, and shows a live number, such as changes a second or how long the last rewind took.
**Back to the town** takes you back.

Every dot travelling the roads is a real change, as it happens, slowed down so you can follow it: a townsfolk
change goes from Postgres through the change feed into the history files and out of the live stream to the
page. Undo sends a dot the other way, to Postgres, and its record then comes back round like any change. A look
back with the slider goes from the history files to the page and never touches Postgres. While the townsfolk
are paused and nobody does anything, the page says it is waiting for changes; nothing is played on a loop.
Put it beside the town and press a disaster button to see it. What you did yourself, in psql, with a button or
with Undo, keeps the words under the diagram until its dot has arrived, so the townsfolk don't talk over it.

![The architecture page with the townsfolk paused, saying it is waiting for changes. "Demolish one house" tears down a house: a red dot with the house on it leaves "You", goes through Postgres, the change feed and the history files, and out of the live stream to the web page. Then Undo sends a green dot from the web page through "Undo and restore" to Postgres, and its record comes back round the same way: "An undo came back: Put back 8 Fern Road and its shop".](docs/flow.gif)

*One house torn down, then one Undo, travelling the diagram with the townsfolk paused so nothing else gets in
the way. Recorded on a real town by [`tools/flowclip.mjs`](tools/flowclip.mjs) ([sharper MP4](docs/flow.mp4)).*

At the normal pace (one townsfolk change a second) every change gets its own dot. With `TOWN_RATE` turned up
for a load test, more come than can be drawn, and the extra ones are only counted ("... more came too fast to
draw"). `node tools/flowcheck.mjs` checks all of this on a running town, with one headless browser on each page:
every townsfolk change makes the whole trip, a `DELETE` in psql travels, Undo on the town page goes out and comes
back, and Pause makes the diagram quiet and say it is waiting.

![The architecture page: the web page, the Go recorder in a fenced yard with live stream, history files, change feed, rewind and undo, then Postgres, the townsfolk and "You", on grass with roads between them. A house demolished by hand is travelling through the history files, an undo is on its way to Postgres, and a look back with the slider is going to the page.](docs/architecture.png)

To stop, run `docker compose down`. The town and its history are still there next time. To start over
with a new town, run `docker compose down -v`, which deletes both.

## How the data flows

```mermaid
flowchart LR
  you["You, in psql<br/>or on the page"] -->|SQL| tables
  folk["Townsfolk<br/>(the simulator)"] -->|"SQL, signed 'townsfolk'"| tables
  subgraph pg["Postgres 18, wal_level=logical"]
    tables[("town tables<br/>REPLICA IDENTITY FULL")] --> wal["write-ahead log"]
    wal --> slot["replication slot undo_town<br/>pgoutput plugin"]
    pauses[("townsfolk.pauses<br/>the pause switch, not recorded")]
  end
  folk -.->|"looks first"| pauses
  slot -->|"committed transactions<br/>with old and new rows"| rec["Recorder (Go)"]
  rec -->|"1 append, fsync"| seg[["segment files<br/>one record per transaction<br/>CRC-32C each"]]
  rec -->|"every ~2,000 changes"| snap[["snapshot files<br/>every table, whole"]]
  rec -.->|"2 confirm the position,<br/>only after the fsync"| slot
  rec -->|"3 server-sent events"| page["The page<br/>canvas, no framework"]
  seg & snap -->|"nearest snapshot<br/>+ replay = any moment"| page
  page -->|"Undo, put back,<br/>Pause, Resume"| rec
  rec -.->|"flips"| pauses
  rec -->|"compensating SQL<br/>in one transaction"| tables
```

Everything flows one way, round a circle. Changes go from the tables through Postgres's own log to the recorder,
onto disk, and only then to the page. When you press Undo, the recorder writes ordinary SQL to the live tables,
and that SQL comes back round the circle like any other change. So an undo is on record too, and can be undone.
Looking at the past never leaves the recorder: it reads its own files and doesn't touch the database.
The pause switch sits beside the town's tables but outside what is recorded, so pausing and resuming
leave no trace in the history ([how pausing works](#how-pausing-works)).

### How a change gets on record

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

## How pausing works

The switch is kept in the database, in a schema of the townsfolk's own: `townsfolk.pauses` has a row for every
pause, with when it began and when it ended. The recorder only follows the tables in `public`, so flipping the
switch is never in the history, and the town's tables stay as they were. The page asks the recorder, the recorder
asks the database, and the slider draws the stretches from that table, which is why they are still there after a
reload.

The townsfolk look at the switch at the start of every transaction. Looking alone would leave a gap: a transaction
that had looked just before you pressed Pause could still commit just after. So every townsfolk transaction first
takes a shared advisory lock (`pg_advisory_xact_lock_shared`), and holds it until it commits. Pause takes the same
lock for itself alone, so it waits for whatever the townsfolk are halfway through, and only then writes the time the
pause began. Every townsfolk change is therefore committed before a pause begins or after it ends, never during it.
`TestPauseStopsTheTownsfolk` checks exactly that against the history, with the townsfolk set to 300 transactions a
second.

## Why these tools

Each choice below had a fair alternative. This is why it went the way it did.

**Postgres's own change feed (logical replication with `pgoutput`)**
- *Instead of triggers that copy each change into an audit table.* Triggers would have to be put on every table,
  add writes to every transaction, and can be switched off or forgotten. The point here is an ordinary database
  that knows nothing about Undo Town. The feed comes from the log that Postgres writes anyway.
- *Instead of polling for rows with a newer `updated_at`.* That needs an extra column, never sees a deleted row,
  and misses every step between two polls.
- *Instead of `wal2json` or another output plugin.* `pgoutput` comes with Postgres (it is what Postgres's own
  replication uses), so there is nothing to install in the server. `pglogrepl` reads its messages.
- *Instead of Debezium and Kafka.* Those are the usual answer when many systems need the changes. Here one
  program does, and a JVM, Kafka and Kafka Connect would be three more things to run, and would hide the part
  that is worth learning.

**`REPLICA IDENTITY FULL`.** By default the feed only says *which* row was updated or deleted (its primary key).
Undo needs every old value, so each update and delete carries the whole old row. The price is a bigger log.
The history files claw some of it back: they keep the old row in full, but only the columns that changed in
the new one.

**A history store of its own, instead of SQLite, a second Postgres or a Kafka topic.** Partly because seeing how it is
done is the point of the project. Partly because what it has to do is narrow: append whole transactions, never change
them, find a moment, and survive being killed. `internal/history` is about 1,900 lines of Go, comments
included. The format:
- *Append-only segment files.* A crash can only damage the very end, which makes checking and repairing simple.
- *One record per transaction*, so a half-applied transaction can never be seen.
- *A CRC-32C checksum per record* finds a torn write. The Castagnoli polynomial is the one modern CPUs
  compute in hardware.
- *Varints and "same as before"* for values keep a change to one column of a wide row small.
- *Snapshots* every few thousand changes keep a rewind short.
- *An index in memory* (time and place of every record, plus 64 bits to rule out records that can't have
  touched a given row) is rebuilt when the files are opened, so it can never disagree with them.

  What it gives up: there are no queries beyond "this moment" and "this row", and nothing is ever thrown away.

**Go.** One static binary in a small Alpine image, with no runtime to install. Goroutines suit a program that reads a
feed, writes to disk and serves a page at the same time. `pgx` and `pglogrepl` are well-established libraries for the
Postgres protocol and the replication messages. Rust would have done the job too. Go was one of the skills this project
was meant to show.

**Server-sent events, instead of a WebSocket.** The live list only flows one way, from the recorder to the page.
SSE is plain HTTP, the browser's `EventSource` reconnects by itself, and neither side needs a library. Clicks go
back as ordinary POST requests.

**A canvas drawn in code, instead of image files or a front-end framework.** Every house, tree and person is a few
lines in `sprites.js`. That keeps the art the project's own, with no licences to track, and the page is plain
JavaScript modules with no build step.

**`/metrics` written by hand, instead of the Prometheus client library.** A few counters, gauges and one histogram in the plain
text format don't need a dependency.

**Docker Compose.** `docker compose up` is all a visitor needs, the versions are pinned, and the recorder runs in a
container of its own, so it can be killed without stopping the town.

## Look inside

See what's in the files, without the page or the database:

```
docker compose exec recorder undo-town history -last 10 -v
```

## The town in one container

`docker compose up` runs Postgres, the recorder and the townsfolk as three containers. For a small machine
that can only run one container (a quarter of a CPU, 1 GiB of memory, a disk that starts empty), there is a
second way, `Dockerfile.demo`. It builds one image with all three inside:

```
docker build -f Dockerfile.demo -t undo-town-demo .
docker run --memory 1g --cpus 0.25 -p 127.0.0.1:8080:8080 undo-town-demo
```

Open <http://127.0.0.1:8080>. It is the same town with the same page, disasters and Undo. Typing SQL by hand
works too, with `docker exec -it <container> psql` (the container's name or id is in `docker ps`), and the
page says so.

**What is inside.** Process 1 is `undo-town demo`, a small supervisor written for this project
([`internal/demo`](internal/demo)). It starts Postgres 18, waits until Postgres says it is ready, then starts
the recorder and, once the recorder is following the change feed, the townsfolk. It starts again any of them that
ends, stops them in reverse order on `docker stop` (so Postgres can finish with a clean checkpoint), and, as
process 1 has to, collects ended processes so none stay behind as zombies. Everything runs as the user
`town` (uid 10001), not root. "Ready" is read from Postgres's `postmaster.pid`, as `pg_ctl -w` does, and
only from a file whose first line is the pid of the Postgres just started: a container stopped with `docker kill`
leaves an old file saying "ready", and on the next `docker start` another program can get the pid written in
it, which Postgres takes for a second postmaster and refuses to start. So process 1 also deletes Postgres's
leftover lock files once, before it starts anything. Postgres has no network port at all: it listens only on a Unix socket inside the
container (`demo/postgresql.conf`), and logging in over TCP is refused even if a port is ever switched on.

**Ready in about a second, on the machine it was measured on.** The town is baked into the image while it is built (`demo/bake.sh`): `initdb`,
the tables and their first inhabitants, the replication slot and the recorder's first snapshot. A new
container copies that baked town (about 47 MB) and carries on from it, so it doesn't wait for any of those steps.

**`GET /healthz`** is answered by the supervisor's own front door on port 8080 from its first moment. It says
`503` with the reason until Postgres is ready, the recorder is recording and the townsfolk are running, then
`200`. Meanwhile every other page gets a small "Undo Town is waking up" page that tries again by itself. After
that the front door hands every request to the recorder, which listens on 127.0.0.1:8091 inside the container.
It keeps checking every second, and answers 503 again while one of the three is down. The recorder has a `/healthz` of
its own too (200 while it follows the change feed), also under Compose.

**Measured** by `node tools/demostats.mjs` on Docker on a Windows desktop PC, with the image started with only
`--memory 1g --cpus 0.25` and `-p`. Full report: [`bench/results/demo.md`](bench/results/demo.md).

| | |
| --- | --- |
| Startup: `docker start` of a new container until `/healthz` says 200 | 0.73 s (median of 3 cold starts; slowest 0.95 s). The first 503 came after 0.17 s |
| Idle memory: townsfolk at their usual pace, nobody watching | 61 MiB (median), 67 MiB at most |
| Busy memory: 5 open pages, a disaster and its Undo back to back, 2 visitors dragging the slider | 72 MiB (median), 79 MiB at most, using the whole quarter CPU |

Memory is counted the way `docker stats` counts it. The cgroup's own peak since the start, file cache included, was 150 MiB.
The busy minute got through 112 disasters, 112 undos and 6,357 rewinds without a failed request. The script
builds the image, starts its own container (`undo-town-demostats`, port 8080), really presses the disasters in
it, and removes it at the end. `--runs`, `--idle` and `--busy` change how long it takes. The same image started
as a website would run it is measured in [Run it as a public demo](#run-it-as-a-public-demo).

## Run it as a public demo

This part is for whoever puts the town on a website, behind a Cloudflare Worker (or another proxy) in a small
container: a quarter of a CPU, 1 GiB of memory, and a disk that starts empty every time the container wakes up.
It is the one-container image from above with **public mode** switched on. Public mode lets strangers in, and
takes away whatever a stranger could misuse.

The Worker that runs it on <https://undo-town.johndoto.com>, woken by a click and with a monthly allowance of
awake hours, is in [`deploy/cloudflare`](deploy/cloudflare/README.md).

![The public demo just after its red button: every house gone and the bar "Deleted 40 buildings and 12 shops, 66 people lost their homes" with Undo. Under the disasters, instead of the psql hint, the page says "The town starts afresh in 29 minutes, so do your worst."](docs/public.png)

*The same page in public mode: no psql hint, and a line saying when the town starts afresh.*

**Start it**

```
docker build -f Dockerfile.demo -t undo-town-demo .
docker run --memory 1g --cpus 0.25 -p 127.0.0.1:8080:8080 -e PUBLIC_MODE=1 -e BEHIND_PROXY=1 -e BASE_PATH=/undo-town/ undo-town-demo
```

Leave out `BASE_PATH` if the town has a host name of its own and lives at `/`. In Git Bash on Windows, put
`MSYS_NO_PATHCONV=1` in front of `docker run` (see [Under a base path](#under-a-base-path)).

**What the Worker needs to know**

- **Port:** the container answers HTTP on **8080** (set `PORT` to change it). There is no TLS inside; the
  Worker does that. Postgres has no port at all.
- **Health:** `GET /healthz` says `503 not yet: <reason>` until Postgres, the recorder and the townsfolk are all
  running and the recorder is recording, then `200 ok: the town is live`. It answers at the root and under `BASE_PATH`, from the
  container's first moment. It also says 503 for the second or so while the town starts afresh (below). Every
  other page meanwhile gets a small "waking up" page that tries again by itself, so a visitor who arrives during
  a cold start lands in the town without doing anything.
- **Cold start:** a container whose disk is empty copies the town baked into the image and is live in about a
  second (measured below). There is nothing to keep between sleeps: each wake-up is a fresh town.
- **Pass requests on as they came:** path (base and all), query, method, body and headers. Two headers matter:
  `CF-Connecting-IP`, which Cloudflare sets, is how the town tells visitors apart for its rate limits (only
  with `BEHIND_PROXY=1`); and the browser's `Sec-Fetch-Site` (or `Origin` with the visitor's `Host`), which is how
  it refuses POSTs from other sites. If the Worker changes `Host` and also drops `Sec-Fetch-Site`, every disaster
  and Undo gets 403.
- **Live streams** are server-sent events (`GET api/events`, from both pages), each open for up to
  `STREAM_IDLE`. The Worker should pass them through as they come, not buffer them. At most 50 are open at once.
- **Sleeping:** with no page open for `IDLE_PAUSE` the townsfolk doze off and the container does next to nothing
  (2% of one CPU, measured below). A page left open but unused closes its stream after `STREAM_IDLE` and then
  asks for nothing, so it doesn't keep the container awake. `GET /healthz` doesn't wake the townsfolk.

**Environment variables.** All of them are optional.

| Variable | What it does |
| --- | --- |
| `PUBLIC_MODE` | `1` or `true` switches public mode on. Unset, or `0`, the town behaves as it does locally. Anything else stops the container at once with a sentence saying so |
| `BEHIND_PROXY` | `1` when Cloudflare (or another proxy you trust) is in front and sets `CF-Connecting-IP`. Only then is that header believed, because anybody can send it. Without it the town goes by the address its front door sees, which behind a proxy may be the same for everybody, so one visitor's rate limit would apply to all |
| `BASE_PATH` | The path the town lives under, such as `/undo-town/`. Unset: `/`. See [Under a base path](#under-a-base-path) |
| `PORT` | The port the container answers on. `8080` unless set; publish the same port with `-p` |
| `STREAM_IDLE` | How long a live stream lasts before it is closed, such as `10m` (the default) or `30s` |
| `RESET_EVERY` | How long a town lives before it starts afresh: `30m` in public mode unless set, at least `10s`, or `0` for never. Unset without public mode: never |
| `RESET_HISTORY_MB` | Start afresh sooner once the history passes this many MB (a million bytes): `64` in public mode unless set, or `0` for no limit |
| `IDLE_PAUSE` | How long the townsfolk go on with no page open before they doze off: `1m` unless set, or `0` for never. Public mode only |
| `TOWN_RATE` | Transactions a second in town, `1` unless set. Higher makes a busier town and a faster-growing history |
| `PSQL_HINT` | The psql command the page suggests. Not shown in public mode |

The image also sets `PGHOST`, `PGUSER` and `PGDATABASE` for its own Postgres; leave those alone.

**Measured** by `node tools/demostats.mjs --public` on Docker on a Windows desktop PC, with the image started with
`--memory 1g --cpus 0.25 -e PUBLIC_MODE=1 -e BEHIND_PROXY=1` and `-p`. Full report:
[`bench/results/demo-public.md`](bench/results/demo-public.md).

| | |
| --- | --- |
| Startup: `docker start` of a new container until `/healthz` says 200 | 0.91 s (median of 3 cold starts; slowest 0.98 s). The first 503 came after 0.23 s |
| Idle memory: no page open, so the townsfolk are asleep (they dozed off 62 s after the start) | 58 MiB (median), 65 MiB at most, 1.9% of one CPU |
| Busy memory: 5 open pages, a disaster and its Undo back to back from 96 different visitor addresses, 2 visitors dragging the slider | 73 MiB (median), 78 MiB at most, using the whole quarter CPU |

The cgroup's own peak, file cache included, was 123 MiB, so 1 GiB leaves plenty of room. The busy minute got through
96 disasters, 96 undos and 5,384 rewinds without a failed request, and stayed under the rate limits (no 429).
With `--public` the script waits until the townsfolk have dozed off before it measures idle, and sends each
disaster and its Undo with a `CF-Connecting-IP` of its own from the range kept for documentation.

### What public mode blocks, and why

Locally, the page answers only to 127.0.0.1 and `localhost`, and has no limits. Public mode changes that, in
[`internal/web/public.go`](internal/web/public.go):

- **Any host name is accepted**, because a website sits in front under its own name. Requests that change
  something must still come from the town's own page: a POST from another site is refused with 403, by Go's
  `CrossOriginProtection`, exactly as locally.
- **`/metrics` is a 404.** It is for the person running the town, not for visitors.
- **No disaster may change more than 2,000 rows.** Each disaster counts what it would reach (shops go down with their
  buildings, people lose their homes) in the same transaction, just before it strikes, and is refused if that is
  over the cap. A fresh town has about 200 rows in all, so every disaster on the page fits; the cap is there in case
  the town ever grows. Unknown disasters are a 404 before the database is asked anything.
- **No undo or restore may change more than 2,000 rows** either. Over that, nothing is changed and the page says so.
- **Every POST is rate-limited**: 8 at once and then one every 2 seconds per visitor, and 30 at once and then 4 a
  second for everybody together. Over that the answer is `429` with `Retry-After` and a friendly sentence the page
  shows in its bar. GETs, such as dragging the slider, aren't limited. A visitor is their address (IPv6: their /64):
  from `CF-Connecting-IP` with `BEHIND_PROXY`, otherwise the address the container's front door saw. This is so
  that one visitor, or one script, can't keep a quarter of a CPU busy for everybody else, or fill the history
  before its next fresh start.
- **Requests are small**: 414 for an address over 2 KiB, 413 for a body over 1 KiB (the page never sends one),
  431 for headers over about 12 KiB. Nothing the page asks for comes near that, and bigger requests would only cost
  memory.
- **At most 50 live streams are open at once**, because each one holds memory and a connection for as long as it
  is open; one more gets `503` and its page tries again by itself a little later.
  **A stream ends after `STREAM_IDLE`.** If somebody has used the page lately, it opens a new one at once and
  misses nothing; otherwise it says "Dozing" (in the header, and on the architecture page under the diagram too)
  until somebody moves the mouse or comes back to the tab. `node tools/dozecheck.mjs` checks this in a headless
  browser on a town started with `PUBLIC_MODE=1 STREAM_IDLE=15s`.
- **psql isn't offered**: the town page hides its hint and the architecture page doesn't mention it, because
  nobody outside can reach Postgres.
- **No endpoint runs SQL from the caller**, in either mode: disasters are presets picked by id, and undo and
  restore take only a record number, a table name that must be in the history, and key values that go to Postgres
  as parameters. `TestPostsTakeNoSQL` lists every POST, so a new one fails it until somebody has looked at it.

The tests in [`internal/web/public_test.go`](internal/web/public_test.go) prove each of these rules, and that none of
them applies with `PUBLIC_MODE` unset. `TestDisastersStayWithinTheirReach` (a Postgres test) checks that each
disaster's count is at least what it really changes, and that one over the cap changes nothing.

Two more things only happen in public mode, so that a town strangers play with stays small and asleep when
nobody is looking: it starts afresh every half hour, and its townsfolk doze off when no page is open. Both are
below.

### Fresh every half hour, asleep when nobody watches

**The town starts afresh.** Whatever strangers do to it, a public town is never older than half an hour: after
`RESET_EVERY` of running, the supervisor stops the townsfolk, the recorder and Postgres in order, throws the running
town away and copies the baked one again, then starts them again, the same way a new container starts. It
does so sooner if the history folder grows past `RESET_HISTORY_MB`, so the small container's disk never fills
up; its size is looked at every 5 seconds. The town's age is kept in the running town's folder, so a container
that is stopped and started again keeps its town only if it isn't due yet. ([`internal/demo/resets.go`](internal/demo/resets.go))

**The page says when.** The front door answers `GET /api/fresh` with which town this is and how long until the
next fresh start (`{"ready":true,"town":…,"in":<ms>,"every":<ms>,"maxHistory":<bytes>}`). Under the disasters the
page says "The town starts afresh in 12 minutes, so do your worst.", counting seconds in the last minute. When the
time comes, it says it is making a fresh town, waits for it, and loads it by itself: the visitor doesn't need to
reload. A fresh start that came early, because of the size limit, is noticed the same way, from the lost live stream.
Without resets (`docker compose up`, or the image without public mode) the page says nothing about them.

**The townsfolk doze off when nobody watches.** Once no page has had a live stream open for `IDLE_PAUSE`, the
recorder flips the same switch as the Pause button, marked as a pause nobody chose (`asleep` in
`townsfolk.pauses`). The container then does next to nothing, and the history doesn't fill with a town living its
life for nobody. The moment somebody opens a page they wake, before the page hears anything, so it never shows
them asleep. A pause that somebody chose with the button is left alone: only Resume ends that. A page that is
itself dozing (see `STREAM_IDLE`) has no stream open, so it counts as nobody. On the timeline, dozes are folded
away like other quiet time; hovering one says "Townsfolk asleep, as nobody was watching". ([`internal/web/idle.go`](internal/web/idle.go))

**A forgotten tab asks for nothing.** While a page is dozing, or its tab is hidden, it makes no requests by
itself: no timeline every few seconds, no asking when the next fresh start is, and no loading the fresh town when
the time is up. Loading it would open a live stream and wake the townsfolk for nobody, and any request keeps the
container from sleeping. Instead the page keeps counting down, says "Time for a fresh town. Move the mouse to see
it." once the time is up, and asks once somebody moves the mouse or comes back to the tab. A page somebody is using
follows a fresh start by itself as before. ([`static/awake.js`](internal/web/static/awake.js))

**Tests.** `TestTheTownStartsFreshAfterItsTime`, `TestTheTownStartsFreshSoonerWhenTheHistoryIsTooBig` and
`TestAKeptTownKeepsItsAge` run the reset loop on real folders with a pretend clock. `TestTheTownsfolkDozeWhenNobodyWatchesAndWakeForAVisitor`
opens and closes real live streams against pretend townsfolk, `TestDozing` (a Postgres test) checks the switch
itself, `internal/web/fresh_test.mjs` the page's countdown, how it follows the town and that a dozing or hidden
page asks nothing until somebody is there, and `internal/web/awake_test.mjs` when a page counts as nobody. To see it
all for real, start the image with short times and run `tools/freshcheck.mjs`, which checks with no page open,
opens one in a headless browser, presses the red button and keeps using the page until the fresh town is there.
Then it leaves three tabs alone (the town, the town in a hidden tab, and the architecture page) through the next
fresh start: they must ask for nothing, the fresh town's townsfolk must doze off on time, and a mouse move or showing
the tab must bring each page into the fresh town. It takes a little over two `RESET_EVERY` periods:

```
docker run --rm -d --name undo-town-fresh -p 127.0.0.1:8099:8080 -e PUBLIC_MODE=1 -e RESET_EVERY=150s -e IDLE_PAUSE=15s -e STREAM_IDLE=15s undo-town-demo
node tools/freshcheck.mjs --container undo-town-fresh --url http://127.0.0.1:8099 --idle 15 --stream-idle 15
```

### Under a base path

The town can live under a path of a bigger website, such as `https://example.org/undo-town/`, as well as at `/`.
Set `BASE_PATH` on the one-container image:

```
docker run --memory 1g --cpus 0.25 -p 127.0.0.1:8080:8080 -e PUBLIC_MODE=1 -e BASE_PATH=/undo-town/ undo-town-demo
```

Then everything is under `/undo-town/`: the town page, the architecture page (`/undo-town/architecture`), their
scripts, styles and pictures, every API call (`/undo-town/api/...`), the live streams (`/undo-town/api/events`),
`/undo-town/api/fresh` and `/undo-town/healthz`. `/undo-town` without its last slash leads to `/undo-town/`, and
any other path is a 404, with one exception: `/healthz` also answers at the root, so a health check doesn't
need to know the base. A proxy or Worker in front should pass the path on as it is, base and all. With
`BASE_PATH` unset, the same image works at `/` as before.

The base may have several parts (`/demos/undo-town/`) made of letters, digits and `- . _ ~`; a missing first or last
slash is added. Anything else stops the container at once with a sentence saying so. In Git Bash on Windows, put
`MSYS_NO_PATHCONV=1` before `docker run`, or Git Bash turns `/undo-town/` into a Windows path on its way in.

**How.** Only the server knows the base. The pages ask for everything with relative URLs (`api/state`, not
`/api/state`), so the browser puts the base in front by itself. The front door takes the base off again before it
looks at the path, so the recorder behind it, and all its routes, stay exactly as they are at `/`
([`internal/basepath`](internal/basepath/basepath.go)). `undo-town record` reads `BASE_PATH` too, if you run the
recorder on its own; `compose.yaml` doesn't pass it on, so `docker compose up` is always at `/`.

**Tests.** `TestThePagesAskWithRelativeURLs` fails if any page, script or style names a path from the root, which
would skip the base. `TestEverythingLivesUnderTheBasePath` asks for every kind of route under a base, locally and in
public mode, and `TestTheGateUnderABasePath` does the same for the front door. For real, `tools/basecheck.mjs`
opens the town in a headless browser, presses the red button and Undo, steps the slider back to the red button and
returns to Live, and follows "How it works" and "Back to the town", while it watches every request the browser
makes: each must stay under the base and be answered, and the live stream must open on both pages. It first waits
up to 30 s for the town to be live, so the two commands can be pasted together:

```
docker run --rm -d --name undo-town-base -p 127.0.0.1:8099:8080 -e PUBLIC_MODE=1 -e BASE_PATH=/undo-town/ undo-town-demo
node tools/basecheck.mjs --url http://127.0.0.1:8099/undo-town/
docker stop undo-town-base
```

In Git Bash on Windows, put `MSYS_NO_PATHCONV=1` in front of `docker run`; otherwise Git Bash turns `/undo-town/`
into a Windows folder, and the town stops at once and says so in `docker logs`.

## Kill it, and measure it

Two commands put the promises to the test. Each starts with a fresh database of its own, apart from the
town, and saves what it found in [`bench/results`](bench/results), as Markdown and as JSON:

```
docker compose -f compose.bench.yaml run --rm crash
docker compose -f compose.bench.yaml run --rm measure
docker compose -f compose.bench.yaml down -v
```

They use the Compose name `undo-town-bench`, so they leave a running town alone. `CRASH_FOR` sets how long the crash
test goes on and `BENCH_CHANGES` how many changes the measurements record, for example
`CRASH_FOR=10m docker compose -f compose.bench.yaml run --rm crash`. Each run overwrites the files in
`bench/results`, so `git diff bench/results` shows how your machine compares with the run below.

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

## Try to break it

Each of these was tried on a running town while this README was written. Keep the page open while you do
them. SQL goes into `docker compose exec db psql -U town town`.

**Undo something that has been changed since.** Press *Paint every roof pink*, then paint one roof again by hand:

```sql
UPDATE buildings SET roof = 'gold' WHERE name = 'The Town Hall';
```

Now press Undo beside *Painted ... roofs pink* in the list (the bar is offering the gold one now, because that came last).
Every other roof gets its old colour back, the Town Hall stays gold, and the bar says: "The Town Hall kept its newer roof."

**Kill the recorder.** Turn the town up with `TOWN_RATE=50 docker compose up -d`, then:

```
docker compose kill recorder
docker compose start recorder
```

The page says *Lost the recorder. Trying again.*, because the recorder also serves it. Once the recorder is back, the
list picks up again with everything the townsfolk did in the meantime, numbered without a hole. Postgres kept those changes for the recorder, because it hadn't confirmed them yet. To do this hundreds of times,
and count every transaction, run the [crash test](#kill-it-and-measure-it).

**Restart the database.** `docker compose restart db`. The recorder logs `not recording, will try again`, and a moment
later goes on from where it was.

**Change a table's shape.** Postgres's change feed doesn't describe a new column, so the recorder can't make sense
of the rows that follow:

```sql
ALTER TABLE trees ADD COLUMN height int;
```

At the next change to a tree, the recorder stops recording `trees`, logs `STOPPED RECORDING A TABLE`, and the page
says so, with a yellow mark on the slider. The other tables go on being recorded. Undo and restore leave `trees`
alone from then on. To get it back, start over with `docker compose down -v`.

**Take away the recorder's bookmark.** While the recorder is stopped, drop its replication slot:

```
docker compose stop recorder
docker compose exec db psql -U town town -c "SELECT pg_drop_replication_slot('undo_town');"
docker compose start recorder
```

The recorder can't know what it missed, so it doesn't pretend. It logs `THERE IS A GAP IN THE HISTORY`, takes a fresh
copy of every table, and the page shows a yellow notice and a yellow mark. The same happens if the recorder is away so
long that Postgres gives up keeping its log (512 MB here).

**Things that do get past it**, on purpose or because Postgres doesn't say:
- `DROP TABLE` sends nothing down the change feed, so the history goes on showing the rows that table had.
- A table created later isn't recorded.
- See [Good to know](#good-to-know) for the rest.

## Good to know

- **It isn't a backup system and isn't for production.** It's a demo: locally for one viewer on one computer,
  answering only on 127.0.0.1, or as a public demo on a website, where it has no logins, keeps strangers within
  small limits and throws its town away every half hour ([public demo](#run-it-as-a-public-demo)).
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

## Not done, or not checked

- **The public demo was never run behind a real Worker.** Everything in [Run it as a public demo](#run-it-as-a-public-demo)
  was checked against the container itself on this PC, with `curl` and a headless browser: a changed `Host` with
  `Sec-Fetch-Site: same-origin` (accepted), a changed `Host` without it (403), `CF-Connecting-IP` with
  `BEHIND_PROXY`. How a Worker passes on headers and server-sent events, and how fast a sleeping Cloudflare
  container wakes, are for whoever sets it up to see.

- **The "how it works" page is small on a phone.** The whole diagram is shrunk to fit, down to half size, so its small print needs zooming in.
  A short window shrinks it a little too (not below 70%), so the news under it stays in view; `tools/fitcheck.mjs`
  checks that at common window sizes.
- **Memory with huge transactions wasn't looked into.** A town that had been through several 200,000-row
  transactions had its recorder at its 384 MB memory limit, restarted by Docker again and again. Fresh towns and
  the million-change measurement stayed far below that. Undoing 200,000 rows took about 19 seconds.
- **The tools prefer Chrome to Edge.** On the build machine, headless Edge 159 often stopped drawing a page's
  animation for good about four seconds after it loaded (even an empty page), which froze the diagram's dots in
  the checks. Headless Chrome didn't. Set `BROWSER` to choose. Whether a visible Edge window
  does the same wasn't checked, because the build opens no windows.
- **One Postgres test failed once and wasn't explained.** `TestRestoreInABusyTown` failed in about 1 of 50 runs
  during the build, and the reason was lost. It couldn't be made to happen again.
- **Postgres really giving up the log** (`wal_status = 'lost'`, past 512 MB) was never tested. A dropped slot was
  (see [Try to break it](#try-to-break-it)), and takes the same path.
- **The diagram in [How the data flows](#how-the-data-flows) was never drawn to check it.** It uses only ordinary
  Mermaid flowchart syntax, which GitHub draws, but no Mermaid was at hand while building.
- **The half-written records in the crash test are made by the test,** because a `SIGKILL` almost never lands inside a write.
- **The crash test and the big measurements were run once, on 13 December 2026,** and not again since. The recorder
  and the history files haven't changed since then; the pages, undo, the pause button and the one-container image
  have. The one-container figures were measured on the final image.
- **Small things:** after a big table restore the undo bar can wrap to three lines, and while you look at the past, an
  "Undone" label in the list describes today, not that moment.

## Where things are

| Folder | What it does |
| --- | --- |
| `internal/recorder` | Follows the change feed and confirms what is on disk |
| `internal/history` | The files: records, checksums, snapshots, finding a moment and rebuilding it |
| `internal/undo` | Takes back one transaction and keeps what came after it, and puts back a row or a table |
| `internal/describe` | Puts a transaction into a plain sentence |
| `internal/town` | The tables, the first inhabitants, the townsfolk, their pause switch and the disasters |
| `internal/web` | The page, the live stream, `/healthz`, `/metrics` for Prometheus, and the rules of public mode (`public.go`) |
| `internal/demo`, `cmd/undo-town/demo.go` | The one-container demo: the supervisor, its front door with `/healthz`, and baking the town |
| `internal/basepath` | Serving everything under a base path such as `/undo-town/` |
| `Dockerfile.demo`, `demo` | The one-container image, its Postgres settings and the script that bakes the town into it |
| `cmd/bench`, `internal/bench` | The crash test and the measurements (see above), with a town-like load |
| `bench/results` | What they found the last time they ran |
| `tools/shot.mjs` | Takes a picture of the page with a headless browser |
| `tools/pictures.mjs` | Takes the pictures in this README on a running town: presses the red button, Undo, Pause and "Demolish one house" for real (`node tools/pictures.mjs docs`) |
| `tools/clip.mjs` | Records the clip at the top: presses the red button and Undo on a running town (`node tools/clip.mjs docs/undo.gif --mp4 docs/undo.mp4`; needs ffmpeg) |
| `tools/flowclip.mjs` | Records one demolished house and its Undo travelling the "how it works" page (`node tools/flowclip.mjs docs/flow.gif --mp4 docs/flow.mp4`; needs ffmpeg). `tools/encode.mjs` turns the frames into GIF and MP4 for both |
| `tools/fitcheck.mjs` | Checks that the "how it works" page fits common windows, with its news in view and readable, and that the diagram keeps its size when the signs' live lines get longer (`node tools/fitcheck.mjs`) |
| `tools/flowcheck.mjs` | Opens the town and the "how it works" page side by side and checks that real changes, a psql `DELETE`, Undo and Pause all show up on the diagram as they should (`node tools/flowcheck.mjs`; uses `docker compose exec` for psql, so add `--project` if the Compose name isn't `undo-town`) |
| `tools/demostats.mjs` | Builds the one-container image and measures its startup and its memory idle and busy (`node tools/demostats.mjs`; saves `bench/results/demo.md`; with `--public`, as a website runs it, `demo-public.md`) |
| `tools/freshcheck.mjs` | Checks the public demo's fresh starts and its dozing townsfolk in a headless browser (see [Fresh every half hour](#fresh-every-half-hour-asleep-when-nobody-watches)) |
| `tools/basecheck.mjs` | Checks a town under its base path in a headless browser: disaster, Undo, the slider and both pages, with every request under the base (see [Under a base path](#under-a-base-path)) |
| `tools/live.mjs` | Waits until a town just started answers 200 on `/healthz`; the two checks above start with it (tested by `tools/live_test.mjs`) |
| `tools/docs_test.mjs` | Checks that every clip and picture the README links to is in `docs`, and that each page has its clip |
| `docs` | The clips and the pictures in this README |

## Settings

`TOWN_RATE` is the number of transactions per second in town. It is 1 unless you set it, for example
with `TOWN_RATE=200 docker compose up` (in PowerShell: `$env:TOWN_RATE=200; docker compose up`).

The one-container image also takes `TOWN_RATE` (`docker run -e TOWN_RATE=5 ...`), and `PORT` for its front door
(8080 unless set; publish the same port with `-p`). `PSQL_HINT` changes the psql command the page suggests.
`PUBLIC_MODE`, `BEHIND_PROXY`, `STREAM_IDLE`, `RESET_EVERY`, `RESET_HISTORY_MB`, `IDLE_PAUSE` and `BASE_PATH` are for
running it on a website: see [Run it as a public demo](#run-it-as-a-public-demo).

## Tests

The logic tests need only Go:

```
go test ./...
```

The undo bar, the slider, the diagram's dots and the README's clips and pictures have a few tests of their own, which need Node 22 or newer and no browser:

```
node --test "internal/web/*_test.mjs" tools/docs_test.mjs tools/demostats_test.mjs tools/live_test.mjs
```

The tests against a real Postgres run in Docker, apart from the town. They restart the recorder over and
over while writers are busy and check that nothing is lost or stored twice. They compare rebuilt moments
with what the real tables held at the time. And they undo every disaster, compare all rows with how they
were, and do it again in a town that is much too busy. One pauses busy townsfolk three times and checks that
nothing of theirs was committed while they were paused:

```
docker compose -f compose.test.yaml run --rm test
docker compose -f compose.test.yaml down -v
```

Known vulnerabilities in the code and the libraries it calls are checked with `govulncheck`. On 14 December 2026 it
reported none, both with Go 1.26.12 (the version the images build with) and with Go 1.27.5:

```
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
```

The crash test and the measurements are described in [Kill it, and measure it](#kill-it-and-measure-it).

Everything used here and its licence is listed in [CREDITS.md](CREDITS.md).

## Licence

MIT: see [LICENSE](LICENSE).
