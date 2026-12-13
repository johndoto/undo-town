package bench

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

// Reset throws away whatever is in the database and builds a fresh town, so that
// each run starts from the same place. It also removes the recorder's slot.
func Reset(ctx context.Context, url string) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	for _, q := range []string{
		`SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name = '` + recorder.Slot + `'`,
		`DROP PUBLICATION IF EXISTS ` + recorder.Publication,
		`DROP SCHEMA public CASCADE`,
		`CREATE SCHEMA public`,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	_, err = town.Found(ctx, conn)
	return err
}

// The mix of transactions, as shares of 1000. Most are one row, as in the town
// itself, but a few are big, so that the recorder also gets killed in the middle
// of writing a large record.
var mix = []struct {
	share int
	what  string
}{
	{550, "someone is in another mood"},  // 1 row
	{200, "a roof gets painted"},         // 1 row
	{120, "a tree is planted or felled"}, // 1 or 2 rows
	{100, "a whole street repaints"},     // the buildings in one row of the map
	{20, "the whole town cheers up"},     // every person
	{10, "a wood grows or is cut down"},  // 200 trees
}

// Writer makes one connection's worth of town life. Each writer plants trees
// in its own corner, far off the map, so writers never fight over a plot.
type Writer struct {
	pool      *pgxpool.Pool
	n         int
	r         *rand.Rand
	people    []int64
	buildings []int64
	streets   []int
	wood      bool // whether this writer's wood is standing

	// LastCommit is how long Postgres took to answer the last COMMIT.
	LastCommit time.Duration
}

// Writers prepares n writers for the town in pool.
func Writers(ctx context.Context, pool *pgxpool.Pool, n int) ([]*Writer, error) {
	var people, buildings []int64
	var streets []int
	for _, q := range []struct {
		sql string
		to  any
	}{
		{`SELECT id FROM people ORDER BY id`, &people},
		{`SELECT id FROM buildings ORDER BY id`, &buildings},
		{`SELECT DISTINCT y FROM buildings ORDER BY y`, &streets},
	} {
		rows, err := pool.Query(ctx, q.sql)
		if err != nil {
			return nil, err
		}
		switch to := q.to.(type) {
		case *[]int64:
			*to, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		case *[]int:
			*to, err = pgx.CollectRows(rows, pgx.RowTo[int])
		}
		if err != nil {
			return nil, err
		}
	}
	if len(people) == 0 || len(buildings) == 0 {
		return nil, errors.New("the town is empty")
	}
	out := make([]*Writer, n)
	for i := range out {
		out[i] = &Writer{pool: pool, n: i, r: rand.New(rand.NewPCG(uint64(i), 42)), people: people, buildings: buildings, streets: streets}
	}
	return out, nil
}

var (
	moods  = []string{"happy", "sleepy", "busy", "chatty", "grumpy", "dreamy"}
	roofs  = []string{"red", "teal", "plum", "slate", "ochre", "moss", "pink"}
	kinds  = []string{"oak", "pine", "birch", "cherry", "apple"}
	corner = 1000 // trees planted by the writers are at x >= corner, off the map
)

// Outcome says what happened to one transaction.
type Outcome int

const (
	Committed Outcome = iota
	RolledBack
	Unsure // COMMIT was sent, and no answer came
)

// Do runs one transaction from the mix, signed with label if it isn't empty. It
// returns how many rows the transaction changed. A transaction that changed
// nothing is rolled back, because it wouldn't be in the history.
func (w *Writer) Do(ctx context.Context, label string) (rows int, out Outcome, err error) {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return 0, RolledBack, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if label != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_logical_emit_message(true, $1, $2)`, recorder.LabelPrefix, label); err != nil {
			return 0, RolledBack, err
		}
	}
	exec := func(sql string, args ...any) error {
		tag, err := tx.Exec(ctx, sql, args...)
		rows += int(tag.RowsAffected())
		return err
	}
	r := w.r
	pick := func(list []string) string { return list[r.IntN(len(list))] }
	lo, hi := corner+w.n*100, corner+w.n*100+40 // this writer's plots for single trees
	switch w.choose() {
	case 0:
		err = exec(`UPDATE people SET mood = $1 WHERE id = $2`, pick(moods), w.people[r.IntN(len(w.people))])
	case 1:
		err = exec(`UPDATE buildings SET roof = $1 WHERE id = $2`, pick(roofs), w.buildings[r.IntN(len(w.buildings))])
	case 2:
		err = exec(`INSERT INTO trees (kind, x, y, size) VALUES ($1, $2, $3, $4) ON CONFLICT (x, y) DO NOTHING`,
			pick(kinds), lo+r.IntN(hi-lo), corner+r.IntN(40), 1+r.IntN(3))
		if err == nil && r.IntN(2) == 0 {
			err = exec(`DELETE FROM trees WHERE id = (SELECT id FROM trees WHERE x >= $1 AND x < $2 ORDER BY random() LIMIT 1)`, lo, hi)
		}
	case 3:
		err = exec(`UPDATE buildings SET roof = $1 WHERE y = $2`, pick(roofs), w.streets[r.IntN(len(w.streets))])
	case 4:
		err = exec(`UPDATE people SET mood = $1`, pick(moods))
	case 5:
		x := hi + 10 // the wood is next to the writer's single trees
		if w.wood {
			err = exec(`DELETE FROM trees WHERE x >= $1 AND x < $2`, x, x+20)
		} else {
			err = exec(`INSERT INTO trees (kind, x, y, size)
				SELECT $1, $2 + i % 20, $3 + i / 20, 1 + i % 3 FROM generate_series(0, 199) i
				ON CONFLICT (x, y) DO NOTHING`, pick(kinds), x, corner)
		}
		if err == nil {
			w.wood = !w.wood
		}
	}
	if err != nil || rows == 0 {
		return 0, RolledBack, err
	}
	begun := time.Now()
	err = tx.Commit(ctx)
	w.LastCommit = time.Since(begun)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return rows, Committed, nil
	case errors.As(err, &pgErr):
		return 0, RolledBack, err // Postgres answered: it didn't happen
	}
	return rows, Unsure, err
}

// N is the writer's number, from 0.
func (w *Writer) N() int { return w.n }

func (w *Writer) choose() int {
	n := w.r.IntN(1000)
	for i, m := range mix {
		if n < m.share {
			return i
		}
		n -= m.share
	}
	return 0
}

// Paced runs fn about rate times a second, shared out over the writers, until
// ctx ends. A rate of 0 means as fast as possible.
func Paced(ctx context.Context, writers []*Writer, rate float64, fn func(w *Writer)) {
	done := make(chan struct{})
	for _, w := range writers {
		go func() {
			defer func() { done <- struct{}{} }()
			start := time.Now()
			for i := 0; ctx.Err() == nil; i++ {
				if rate > 0 {
					next := start.Add(time.Duration(float64(i) * float64(len(writers)) / rate * float64(time.Second)))
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Until(next)):
					}
				}
				fn(w)
			}
		}()
	}
	for range writers {
		<-done
	}
}
