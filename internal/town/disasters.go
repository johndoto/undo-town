package town

import (
	"context"
	"errors"
	"fmt"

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
	// Reach counts, before the disaster strikes, how many rows it would change
	// at most, counting what goes down with them (shops with their buildings,
	// people losing their homes). The public demo refuses a disaster that
	// reaches too far. It is never sent to the page.
	Reach string `json:"-"`
}

// Disasters lists them, with the worst first. All of them are presets: the page
// can only pick one by its id, never send SQL of its own.
var Disasters = []Disaster{
	{"delete-buildings", "Delete every building", `DELETE FROM buildings;`,
		"A DELETE without a WHERE. The shops go down with their buildings, and everybody loses their home.",
		`SELECT (SELECT count(*) FROM buildings) + (SELECT count(*) FROM shops) + (SELECT count(*) FROM people WHERE home_id IS NOT NULL)`},
	{"paint-roofs", "Paint every roof pink", `UPDATE buildings SET roof = 'pink';`,
		"An UPDATE without a WHERE.",
		`SELECT count(*) FROM buildings`},
	{"demolish-one", "Demolish one house", `DELETE FROM buildings WHERE id = (SELECT id FROM buildings WHERE kind <> 'townhall' ORDER BY random() LIMIT 1);`,
		"Some house or other. Somebody probably lives there.",
		// The house is picked at random, so count for the fullest one.
		`SELECT coalesce(max(1 + (SELECT count(*) FROM shops s WHERE s.building_id = b.id) + (SELECT count(*) FROM people p WHERE p.home_id = b.id)), 0)
		   FROM buildings b WHERE kind <> 'townhall'`},
	{"truncate", "Empty the whole town", `TRUNCATE buildings, shops, people, trees;`,
		"Postgres doesn't even say which rows a TRUNCATE removed.",
		`SELECT (SELECT count(*) FROM buildings) + (SELECT count(*) FROM shops) + (SELECT count(*) FROM people) + (SELECT count(*) FROM trees)`},
}

// ErrNoSuchDisaster means that the id isn't in Disasters.
var ErrNoSuchDisaster = errors.New("there is no such disaster")

// TooBig is the answer when a disaster would change more rows than allowed.
// Nothing was changed then.
type TooBig struct{ Rows, Max int64 }

func (e TooBig) Error() string {
	return fmt.Sprintf("That would change %d rows, and here a disaster may change at most %d. The town is safe, for now.", e.Rows, e.Max)
}

// Strike runs a disaster for real and returns the number of rows it hit. Postgres
// doesn't count them for a TRUNCATE, and then it returns -1.
func Strike(ctx context.Context, conn *pgx.Conn, id string) (int64, error) {
	return StrikeWithin(ctx, conn, id, 0)
}

// StrikeWithin is Strike, but refuses with TooBig if the disaster would change
// more than maxRows rows. It counts first and strikes in the same transaction.
// The townsfolk may add a row or two in between, so the cap holds to within
// a few rows, which is all it is for. A maxRows of 0 means no cap, and then the
// disaster runs on its own, exactly as it is shown on the page.
func StrikeWithin(ctx context.Context, conn *pgx.Conn, id string, maxRows int64) (int64, error) {
	for _, d := range Disasters {
		if d.ID != id {
			continue
		}
		for try := 1; ; try++ {
			tag, err := strike(ctx, conn, d, maxRows)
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

func strike(ctx context.Context, conn *pgx.Conn, d Disaster, maxRows int64) (pgconn.CommandTag, error) {
	if maxRows <= 0 {
		return conn.Exec(ctx, d.SQL)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var reach int64
	if err := tx.QueryRow(ctx, d.Reach).Scan(&reach); err != nil {
		return pgconn.CommandTag{}, fmt.Errorf("counting what %s would change: %w", d.ID, err)
	}
	if reach > maxRows {
		return pgconn.CommandTag{}, TooBig{reach, maxRows}
	}
	tag, err := tx.Exec(ctx, d.SQL)
	if err != nil {
		return tag, err
	}
	return tag, tx.Commit(ctx)
}
