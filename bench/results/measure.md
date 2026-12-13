# Measurements

Made by `docker compose -f compose.bench.yaml run --rm measure` on 2026-12-13 15:16 UTC.

Machine: Docker on a Windows desktop PC, 32 CPUs visible to Docker, linux/amd64, Go 1.26.12, Postgres 18.7. The writers, the recorder and Postgres all share it.

8 connections wrote town life: mostly one row at a time (moods, roofs, trees), sometimes a whole street
or the whole town, now and then a wood of 200 trees. Each transaction is signed, as the townsfolk's are.

## Changes per second and commit-to-capture delay

Delay is from the commit time that Postgres gives a transaction until the transaction is on the recorder's disk,
synced, and readable from the history. For comparison, the last column is how long Postgres itself took to answer
COMMIT. Postgres only sends a transaction down the change feed once its own log is safely on disk, so a slow flush
of its log shows up in both.

| Writing | Transactions/s | Changes/s | Delay p50 | Delay p99 | Delay max | COMMIT p99 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| steady, 100 transactions a second | 100 | 511 | 2.5 ms | 76 ms | 128 ms | 50 ms |
| steady, 1000 transactions a second | 998 | 5061 | 2.7 ms | 65 ms | 196 ms | 10 ms |
| as fast as the writers can | 5648 | 28954 | 13 ms | 27 ms | 199 ms | 2.4 ms |

The last row is the most that was written and recorded: 173463 transactions with 889248 changes in 30.7 seconds,
counted until the last of them was on disk. The recorder kept up all the while (see its delay), so the limit here was
the writers and Postgres on this machine, not the recorder. Its own limit is higher, and wasn't reached.

## Rewinding

1000 past moments, picked at random over the whole history, each asked for as the page does (`GET /api/state?at=`)
and timed until the whole answer (193 KB on average) had arrived. Each one is the nearest snapshot plus the changes since.

| | p50 | p99 (the slowest 1%) | max |
| --- | ---: | ---: | ---: |
| Rewind | 3.7 ms | 12 ms | 14 ms |
| Story of one person (`GET /api/row`, newest 60 of about 5772 changes) | 2.1 ms | 4.3 ms | 5.3 ms |

## Disk

| | |
| --- | ---: |
| Changes recorded | 1000760 in 195437 records |
| Segment files | 55 MB |
| Snapshots | 22 MB in 224 files (the town has 7156 rows) |
| **Disk per million changes** | **77 MB** (55 MB of it segments) |
| Opening the whole history (every checksum is checked) | 382 ms |
| Memory it holds once open | 10 MB |
