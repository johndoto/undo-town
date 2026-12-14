package town

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Disaster is a terrible idea with a button on the page. The button shows the very
// SQL that gets run.
type Disaster struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	SQL   string `json:"sql"`
	Moral string `json:"moral"`
}

// Disasters lists them, with the worst first.
var Disasters = []Disaster{
	{"delete-buildings", "Delete every building", `DELETE FROM buildings;`,
		"A DELETE without a WHERE. The shops go down with their buildings, and everybody loses their home."},
	{"paint-roofs", "Paint every roof pink", `UPDATE buildings SET roof = 'pink';`,
		"An UPDATE without a WHERE."},
	{"demolish-one", "Demolish one house", `DELETE FROM buildings WHERE id = (SELECT id FROM buildings WHERE kind <> 'townhall' ORDER BY random() LIMIT 1);`,
		"Some house or other. Somebody probably lives there."},
	{"truncate", "Empty the whole town", `TRUNCATE buildings, shops, people, trees;`,
		"Postgres doesn't even say which rows a TRUNCATE removed."},
}

// ErrNoSuchDisaster means that the id isn't in Disasters.
var ErrNoSuchDisaster = errors.New("there is no such disaster")

// Strike runs a disaster for real and returns the number of rows it hit. Postgres
// doesn't count them for a TRUNCATE, and then it returns -1.
func Strike(ctx context.Context, conn *pgx.Conn, id string) (int64, error) {
	for _, d := range Disasters {
		if d.ID != id {
			continue
		}
		for try := 1; ; try++ {
			tag, err := conn.Exec(ctx, d.SQL)
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "40P01" && try < 5 {
				continue // we and the townsfolk were waiting for each other
			}
			if tag.String() == "TRUNCATE TABLE" {
				return -1, err
			}
			return tag.RowsAffected(), err
		}
	}
	return 0, ErrNoSuchDisaster
}
