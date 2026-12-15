# Credits

The project itself is under the MIT licence: see [LICENSE](LICENSE).

All art is made for this project and drawn in code (`internal/web/static/sprites.js`, `ground.js` and
`icon.svg`). There are no image files, sounds or fonts from elsewhere. The page uses the fonts that are
already on the visitor's computer.

## Go libraries

| Library | Licence | Used for |
| --- | --- | --- |
| [jackc/pgx](https://github.com/jackc/pgx) | MIT | Talking to Postgres |
| [jackc/pglogrepl](https://github.com/jackc/pglogrepl) | MIT | Messages of the change feed |
| [jackc/pgio](https://github.com/jackc/pgio), [pgpassfile](https://github.com/jackc/pgpassfile), [pgservicefile](https://github.com/jackc/pgservicefile), [puddle](https://github.com/jackc/puddle) | MIT | Needed by the two above |
| [golang.org/x/sync](https://pkg.go.dev/golang.org/x/sync), [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | BSD 3-Clause | Needed by pgx |

## Docker images

| Image | Licence of the main software |
| --- | --- |
| [postgres](https://hub.docker.com/_/postgres), also the base of the one-container image (`Dockerfile.demo`) | PostgreSQL Licence |
| [golang](https://hub.docker.com/_/golang), only to build, test and measure | BSD 3-Clause |
| [alpine](https://hub.docker.com/_/alpine) | Various open source licences, per package |

## Tools used to check it

These were run while building, and aren't part of the project or shipped with it:

| Tool | Licence | Used for |
| --- | --- | --- |
| [govulncheck](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) (golang.org/x/vuln) | BSD 3-Clause | Looks for known vulnerabilities in the code and the libraries it calls (see the README's "Tests") |

## Tools used to make the clip and the pictures

The clips and pictures in `docs` show this project's own page, recorded on this project's own town. The pointer in
the town's clip is drawn by `tools/clip.mjs`. These programs made them but aren't part of the project and aren't shipped with it:

| Tool | Licence | Used for |
| --- | --- | --- |
| [Node.js](https://nodejs.org) | MIT | Runs `tools/shot.mjs`, `tools/pictures.mjs`, `tools/clip.mjs`, `tools/flowclip.mjs`, `tools/encode.mjs`, `tools/fitcheck.mjs`, `tools/flowcheck.mjs`, `tools/dozecheck.mjs`, `tools/freshcheck.mjs`, `tools/basecheck.mjs`, `tools/live.mjs`, `tools/demostats.mjs`, `tools/docs_test.mjs` and the page's tests |
| A Chromium-based browser, headless | [Chromium](https://www.chromium.org): BSD 3-Clause | Draws the page for the pictures and the clip (`public.png` is the public demo, taken the same way) |
| [FFmpeg](https://ffmpeg.org) | LGPL 2.1 or later (the builds used are GPL) | Turns the recorded frames into `undo.gif` and `undo.mp4`, and (with `flowclip.mjs`) `flow.gif` and `flow.mp4`, the clip of the architecture page |

The diagram in the README is written in [Mermaid](https://mermaid.js.org) (MIT), which GitHub draws.
