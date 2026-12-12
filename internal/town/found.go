package town

import (
	"context"
	_ "embed"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed schema.sql
var schema string

// Found builds the town if the database doesn't have one yet. Tables and first
// inhabitants arrive in one transaction, so nobody ever sees half a town. It
// checks for the tables and not for rows: an empty town may be somebody's doing,
// and it isn't ours to repair.
func Found(ctx context.Context, conn *pgx.Conn) (bool, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('public.buildings') IS NOT NULL`).Scan(&exists); err != nil || exists {
		return false, err
	}
	if _, err := tx.Exec(ctx, schema); err != nil {
		return false, fmt.Errorf("creating the tables: %w", err)
	}
	if err := settle(ctx, tx); err != nil {
		return false, fmt.Errorf("settling the town: %w", err)
	}
	return true, tx.Commit(ctx)
}

const (
	firstHouses = 39 // a few plots stay free for later
	firstPeople = 64
	firstShops  = 10
	firstTrees  = 88
)

// settle fills the empty tables. The random numbers are fixed, so every visitor
// starts with the same town.
func settle(ctx context.Context, tx pgx.Tx) error {
	r := rand.New(rand.NewPCG(7, 11))
	b := &pgx.Batch{}
	for _, rd := range roads {
		b.Queue(`INSERT INTO roads VALUES ($1, $2, $3)`, rd.x, rd.y, rd.surface)
	}
	age := func() time.Time { return time.Now().AddDate(0, 0, -30-r.IntN(9000)) }
	b.Queue(`INSERT INTO buildings (name, kind, x, y, floors, walls, roof, built_at) VALUES ('The Town Hall', 'townhall', $1, $2, 2, 'cream', 'teal', $3)`, hall.x, hall.y, age())
	order := r.Perm(len(plots))[:firstHouses]
	for i, n := range order {
		p := plots[n]
		kind, floors := randomHouse(r)
		if i < 2 {
			kind, floors = "windmill", 2
		}
		b.Queue(`INSERT INTO buildings (name, kind, x, y, floors, walls, roof, built_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			address(p), kind, p.x, p.y, floors, pick(r, walls), pick(r, roofs), age())
	}
	// Building 1 is the town hall, 2 and 3 are the windmills.
	for range firstPeople {
		b.Queue(`INSERT INTO people (name, home_id, shirt, hair, mood) VALUES ($1, $2, $3, $4, $5)`,
			personName(r), 4+r.IntN(firstHouses-2), pick(r, shirts), pick(r, hairs), pick(r, moods))
	}
	for i := range firstShops {
		t := trades[i%len(trades)]
		b.Queue(`INSERT INTO shops (building_id, name, trade, special) VALUES ($1, $2, $3, $4)`,
			4+i*3, pick(r, firstNames)+"'s "+t.title, t.name, pick(r, t.specials))
	}
	for _, n := range r.Perm(len(meadow))[:firstTrees] {
		b.Queue(`INSERT INTO trees (kind, x, y, size) VALUES ($1, $2, $3, $4)`, pick(r, woods), meadow[n].x, meadow[n].y, 1+r.IntN(3))
	}
	return tx.SendBatch(ctx, b).Close()
}

func randomHouse(r *rand.Rand) (kind string, floors int) {
	switch n := r.IntN(10); {
	case n < 4:
		return "cottage", 1
	case n < 7:
		return "house", 1 + r.IntN(2)
	default:
		return "townhouse", 2 + r.IntN(2)
	}
}
