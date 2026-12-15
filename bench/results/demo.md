# The town in one container: startup and memory

Measured by `node tools/demostats.mjs` on 2026-12-15 00:20 UTC, on Docker 29.10.1 (linux/amd64) on a Windows desktop PC.
Image `undo-town-demo` (498 MiB unpacked), started with `docker run --memory 1g --cpus 0.25 -p ...` and nothing else.

## Startup

From `docker start` of a new container (so the baked town is copied, as on a fresh machine) until GET /healthz answers 200.
3 cold starts.

| | median | slowest | fastest |
|---|---|---|---|
| /healthz answers at all (503) | 0.17 s | 0.20 s | 0.17 s |
| /healthz answers 200, the town is live | 0.73 s | 0.95 s | 0.73 s |
| the same, as the supervisor's own log says it | 0.55 s | 0.75 s | 0.54 s |

The first two include Docker starting the container on this machine; the last one counts from the
moment the supervisor itself began.

## Memory

Read from the container's cgroup about every 2 s. Memory is counted the way `docker stats` counts it: all the
container's memory minus the file cache the kernel can drop at once. CPU is the share of one CPU used
between two readings; the container may use 25%. "Peak" is the cgroup's own highest mark (memory.peak) since
the container started, file cache included, so it is always the larger figure.

| | samples | median | highest | peak | CPU median | CPU highest |
|---|---|---|---|---|---|---|
| Idle memory: the townsfolk at their usual pace, nobody watching (60 s) | 29 | 61 MiB | 67 MiB | 135 MiB | 1.7% | 4.5% |
| Busy memory: visitors at work (60 s) | 25 | 72 MiB | 79 MiB | 150 MiB | 24.9% | 25.8% |

"Busy" means 5 live streams open (as 5 open pages), a disaster and its Undo one after the other
without a pause (112 disasters and 112 undos), and two visitors dragging the slider without a pause
(6357 past towns rebuilt), all at once. Requests that failed: 0.

Resident memory per process at the end of the busy part (`ps`, shared pages counted in each):

| RSS | process |
|---|---|
| 22 MiB | postgres -D /town/live/pg |
| 20 MiB | /usr/local/bin/undo-town record |
| 19 MiB | undo-town demo |
| 18 MiB | postgres: town town [local] idle |
| 15 MiB | postgres: town town [local] idle |
| 14 MiB | postgres: walsender town town [local] START_REPLICATION |
| 14 MiB | /usr/local/bin/undo-town simulate |
| 8 MiB | postgres: io worker 0 |
| 8 MiB | postgres: autovacuum launcher |
| 7 MiB | postgres: logical replication launcher |
| 7 MiB | postgres: walwriter |
| 6 MiB | postgres: io worker 1 |
| 6 MiB | postgres: background writer |
| 5 MiB | postgres: checkpointer |
| 5 MiB | postgres: io worker 2 |
