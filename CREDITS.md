# Credits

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
| [postgres](https://hub.docker.com/_/postgres) | PostgreSQL Licence |
| [golang](https://hub.docker.com/_/golang), only to build, test and measure | BSD 3-Clause |
| [alpine](https://hub.docker.com/_/alpine) | Various open source licences, per package |
