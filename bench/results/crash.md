# Crash test: PASSED

Made by `docker compose -f compose.bench.yaml run --rm crash` on 2026-12-13 15:12 UTC.

Machine: Docker on a Windows desktop PC, 32 CPUs visible to Docker, linux/amd64, Go 1.26.12, Postgres 18.7.

For 121 seconds, 8 connections wrote to the town as fast as they could, and the recorder was killed
with SIGKILL at random moments: no warning, no flushing, no closing of files. Each time it was started again.
Every transaction carried a label of its own, so each one could be looked for in the history afterwards.

| | |
| --- | ---: |
| Kills | 75 |
| of which while it was still starting up | 12 |
| Kills after which the test also left the first part of a record at the end of the newest file | 25 |
| Starts that found a half-written record and cut it off | 25 |
| Starts where the files held transactions that Postgres hadn't yet been told were safe (they must not be stored twice) | 24 |
| Transactions committed by the writers | 700949 |
| Rows they changed | 3561612 |
| Transactions per second, on average | 5783 |
| Transactions Postgres refused (deadlocks and the like: never committed, so not expected) | 8 |

**What the history holds**

| | |
| --- | ---: |
| Committed transactions found | 700949 of 700949 |
| Lost: committed, but not in the history | 0 |
| Doubled: in the history more than once | 0 |
| With a different number of rows than were changed | 0 |
| With a label nobody committed | 0 |
| Out of log order | 0 |
| Gaps reported | 0 |
| COMMITs that got no answer (may be there once, never twice) | 1, 0 found |
| Last moment in the history is the same as the real tables, value for value | yes |
