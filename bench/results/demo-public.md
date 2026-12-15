# The town in one container: startup and memory

Measured by `node tools/demostats.mjs` on 2026-12-15 00:18 UTC, on Docker 29.10.1 (linux/amd64) on a Windows desktop PC.
Image `undo-town-demo` (498 MiB unpacked), started with `docker run --memory 1g --cpus 0.25 -e PUBLIC_MODE=1 -e BEHIND_PROXY=1 -p ...` and nothing else.

## Startup

From `docker start` of a new container (so the baked town is copied, as on a fresh machine) until GET /healthz answers 200.
3 cold starts.

| | median | slowest | fastest |
|---|---|---|---|
| /healthz answers at all (503) | 0.23 s | 0.32 s | 0.23 s |
| /healthz answers 200, the town is live | 0.91 s | 0.98 s | 0.89 s |
| the same, as the supervisor's own log says it | 0.68 s | 0.72 s | 0.68 s |

The first two include Docker starting the container on this machine; the last one counts from the
moment the supervisor itself began.

## Memory

Read from the container's cgroup about every 2 s. Memory is counted the way `docker stats` counts it: all the
container's memory minus the file cache the kernel can drop at once. CPU is the share of one CPU used
between two readings; the container may use 25%. "Peak" is the cgroup's own highest mark (memory.peak) since
the container started, file cache included, so it is always the larger figure.

| | samples | median | highest | peak | CPU median | CPU highest |
|---|---|---|---|---|---|---|
| Idle memory: nobody watching, so the townsfolk are asleep (60 s) | 28 | 58 MiB | 65 MiB | 123 MiB | 1.9% | 3.2% |
| Busy memory: visitors at work (60 s) | 25 | 73 MiB | 78 MiB | 123 MiB | 24.7% | 26.0% |

"Busy" means 5 live streams open (as 5 open pages), a disaster and its Undo one after the other
without a pause (96 disasters and 96 undos), and two visitors dragging the slider without a pause
(5384 past towns rebuilt), all at once. Requests that failed: 0.

Public mode was on, so its limits applied. Idle was measured once the townsfolk had dozed off,
62 s after the container went live with no page open. In the busy part each disaster and its Undo
came from one of 96 visitor addresses in turn (sent as CF-Connecting-IP), as strangers on a website would.
That stayed under the rate limits: no request got a 429.

Resident memory per process at the end of the busy part (`ps`, shared pages counted in each):

| RSS | process |
|---|---|
| 22 MiB | postgres -D /town/live/pg |
| 20 MiB | /usr/local/bin/undo-town record |
| 18 MiB | postgres: town town [local] idle |
| 17 MiB | undo-town demo |
| 16 MiB | /usr/local/bin/undo-town simulate |
| 15 MiB | postgres: town town [local] idle |
| 15 MiB | postgres: town town [local] idle |
| 14 MiB | postgres: walsender town town [local] START_REPLICATION |
| 9 MiB | postgres: io worker 0 |
| 8 MiB | postgres: autovacuum launcher |
| 7 MiB | postgres: logical replication launcher |
| 7 MiB | postgres: walwriter |
| 6 MiB | postgres: background writer |
| 6 MiB | postgres: io worker 1 |
| 6 MiB | postgres: checkpointer |
| 5 MiB | postgres: io worker 2 |
