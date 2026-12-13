package town

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// headcount is what the townsfolk look at before deciding what to do next.
type headcount struct {
	buildings, people, homeless, shops, trees int
}

// event is one small thing that can happen in town, as one transaction.
type event struct {
	name string
	// weight says how likely it is, given the town. Zero means not now.
	weight func(h headcount) int
	do     func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error
}

func always(n int) func(headcount) int { return func(headcount) int { return n } }

// when gives a weight of n only if a condition holds. The conditions pull the
// town back towards its normal size, so it neither dies out nor fills up.
func when(n int, ok func(h headcount) bool) func(headcount) int {
	return func(h headcount) int {
		if ok(h) {
			return n
		}
		return 0
	}
}

// A town with fewer buildings than this has just had a disaster.
const ruined = firstHouses / 2

func run(sql string, args ...any) func(context.Context, pgx.Tx, *rand.Rand) error {
	return func(ctx context.Context, tx pgx.Tx, _ *rand.Rand) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}
}

var events = []event{
	{"someone is in another mood", always(22), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		_, err := tx.Exec(ctx, `UPDATE people SET mood = $1 WHERE id = (SELECT id FROM people WHERE mood <> $1 ORDER BY random() LIMIT 1)`, pick(r, moods))
		return err
	}},
	{"someone moves to town", when(12, func(h headcount) bool { return h.people < 72 && h.buildings > ruined }), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		_, err := tx.Exec(ctx, `INSERT INTO people (name, home_id, shirt, hair)
			SELECT $1, b.id, $2, $3 FROM buildings b
			WHERE b.kind NOT IN ('townhall', 'windmill') AND (SELECT count(*) FROM people p WHERE p.home_id = b.id) < b.floors + 1
			ORDER BY random() LIMIT 1`, personName(r), pick(r, shirts), pick(r, hairs))
		return err
	}},
	{"someone leaves for the big city", when(10, func(h headcount) bool { return h.people > 56 }),
		run(`DELETE FROM people WHERE id = (SELECT id FROM people ORDER BY random() LIMIT 1)`)},
	{"someone moves house", always(8), run(`
		UPDATE people SET home_id = (SELECT b.id FROM buildings b WHERE b.kind NOT IN ('townhall', 'windmill')
			AND (SELECT count(*) FROM people p WHERE p.home_id = b.id) < b.floors + 1 ORDER BY random() LIMIT 1)
		WHERE id = (SELECT id FROM people WHERE home_id IS NOT NULL ORDER BY random() LIMIT 1)
			AND EXISTS (SELECT FROM buildings WHERE kind NOT IN ('townhall', 'windmill'))`)},
	{"someone without a home finds one", when(30, func(h headcount) bool { return h.homeless > 0 && h.buildings > ruined }), run(`
		UPDATE people SET home_id = h.id, mood = 'happy'
		FROM (SELECT b.id FROM buildings b WHERE b.kind NOT IN ('townhall', 'windmill') ORDER BY random() LIMIT 1) h
		WHERE people.id = (SELECT id FROM people WHERE home_id IS NULL ORDER BY random() LIMIT 1)`)},
	{"a roof gets painted", always(12), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		_, err := tx.Exec(ctx, `UPDATE buildings SET roof = $1 WHERE id = (SELECT id FROM buildings WHERE roof <> $1 ORDER BY random() LIMIT 1)`, pick(r, roofs))
		return err
	}},
	{"walls get painted", always(5), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		_, err := tx.Exec(ctx, `UPDATE buildings SET walls = $1 WHERE id = (SELECT id FROM buildings WHERE walls <> $1 ORDER BY random() LIMIT 1)`, pick(r, walls))
		return err
	}},
	{"a shop has a new special", always(10), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		var id int64
		var trade, special string
		if err := tx.QueryRow(ctx, `SELECT id, trade, special FROM shops ORDER BY random() LIMIT 1`).Scan(&id, &trade, &special); err != nil {
			return err
		}
		for _, t := range trades {
			if t.name == trade {
				_, err := tx.Exec(ctx, `UPDATE shops SET special = $1 WHERE id = $2`, other(r, t.specials, special), id)
				return err
			}
		}
		return nil
	}},
	{"a shop opens or closes its doors", always(10), run(`UPDATE shops SET is_open = NOT is_open
		WHERE id = (SELECT id FROM shops ORDER BY is_open, random() LIMIT 1 OFFSET floor(random() * 3))`)},
	{"someone starts a shop", when(6, func(h headcount) bool { return h.shops < 13 && h.buildings > ruined }), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		t := pick(r, trades)
		_, err := tx.Exec(ctx, `INSERT INTO shops (building_id, name, trade, special)
			SELECT b.id, $1, $2, $3 FROM buildings b LEFT JOIN shops s ON s.building_id = b.id
			WHERE s.id IS NULL AND b.kind IN ('house', 'townhouse') ORDER BY random() LIMIT 1`,
			pick(r, firstNames)+"'s "+t.title, t.name, pick(r, t.specials))
		return err
	}},
	{"a shop shuts for good", when(4, func(h headcount) bool { return h.shops > 9 }),
		run(`DELETE FROM shops WHERE id = (SELECT id FROM shops ORDER BY random() LIMIT 1)`)},
	{"a tree is planted", when(8, func(h headcount) bool { return h.trees < 98 }), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		p := pick(r, meadow)
		_, err := tx.Exec(ctx, `INSERT INTO trees (kind, x, y) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, pick(r, woods), p.x, p.y)
		return err
	}},
	{"a tree grows", always(10), run(`UPDATE trees SET size = size + 1 WHERE id = (SELECT id FROM trees WHERE size < 3 ORDER BY random() LIMIT 1)`)},
	{"a tree is cut down", when(6, func(h headcount) bool { return h.trees > 82 }),
		run(`DELETE FROM trees WHERE id = (SELECT id FROM trees WHERE size = 3 ORDER BY random() LIMIT 1)`)},
	{"a house is built", when(7, func(h headcount) bool { return h.buildings < len(plots)-1 }), func(ctx context.Context, tx pgx.Tx, r *rand.Rand) error {
		// The new owners move in along with the last brick, in the same transaction.
		p := pick(r, plots)
		kind, floors := randomHouse(r)
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO buildings (name, kind, x, y, floors, walls, roof) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT DO NOTHING RETURNING id`, address(p), kind, p.x, p.y, floors, pick(r, walls), pick(r, roofs)).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO people (name, home_id, shirt, hair, mood) VALUES ($1, $2, $3, $4, 'proud')`, personName(r), id, pick(r, shirts), pick(r, hairs))
		return err
	}},
	{"a house gets another floor", always(3), run(`UPDATE buildings SET floors = floors + 1
		WHERE id = (SELECT id FROM buildings WHERE kind IN ('house', 'townhouse') AND floors < 3 ORDER BY random() LIMIT 1)`)},
	{"an old house is torn down", when(3, func(h headcount) bool { return h.buildings > firstHouses }), run(`
		DELETE FROM buildings WHERE id = (SELECT b.id FROM buildings b LEFT JOIN shops s ON s.building_id = b.id
			WHERE b.kind NOT IN ('townhall', 'windmill') AND s.id IS NULL ORDER BY random() LIMIT 1)`)},
}

// Signature is the note that the townsfolk attach to their transactions.
const Signature = "townsfolk"

// shock is how long the builders sit on their hands after a disaster. It leaves
// time to look at the ruins and press Undo before new houses take the plots.
const shock = 3 * time.Minute

// Live makes things happen, about rate transactions per second, until ctx ends.
func Live(ctx context.Context, pool *pgxpool.Pool, rate float64, log *slog.Logger) {
	if rate <= 0 {
		log.Info("the town is asleep: the rate is 0")
		<-ctx.Done()
		return
	}
	// The pause button needs its switch, even in a database that is older than it.
	for PrepareSwitch(ctx, pool) != nil {
		if ctx.Err() != nil {
			return
		}
		log.Warn("can't make the switch for the pause button yet, will try again")
		time.Sleep(time.Second)
	}
	workers := min(1+int(rate/150), 16)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() { live(ctx, pool, rate/float64(workers), uint64(w), log) })
	}
	wg.Wait()
}

func live(ctx context.Context, pool *pgxpool.Pool, rate float64, worker uint64, log *slog.Logger) {
	r := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), worker))
	gap := float64(time.Second) / rate
	next := time.Now()
	var ruinedSince, lastComplaint time.Time
	paused := false
	for {
		// An uneven beat feels more natural than a metronome.
		next = next.Add(time.Duration(gap * (0.5 + r.Float64())))
		if late := time.Since(next); late > time.Second {
			next = time.Now() // too far behind to catch up, so don't try
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		err := happen(ctx, pool, r, &ruinedSince)
		if now := errors.Is(err, ErrPaused); now != paused && (now || err == nil) {
			paused = now
			if worker == 0 {
				log.Info(map[bool]string{true: "the townsfolk are paused", false: "the townsfolk go on"}[paused])
			}
		}
		var pe *pgconn.PgError
		switch {
		case paused:
			// Look at the switch a few times a second, whatever the rate.
			next = time.Now().Add(250 * time.Millisecond)
		case err == nil, ctx.Err() != nil, errors.Is(err, pgx.ErrNoRows):
		case errors.As(err, &pe) && (pe.Code[:2] == "23" || pe.Code[:2] == "40"):
			// Two things happened to the same house at once. One of them didn't.
		case time.Since(lastComplaint) > 10*time.Second:
			lastComplaint = time.Now()
			log.Warn("nothing is happening in town", "reason", err)
		}
	}
}

func happen(ctx context.Context, pool *pgxpool.Pool, r *rand.Rand, ruinedSince *time.Time) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := awake(ctx, tx); err != nil {
			return err
		}
		var h headcount
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM buildings), (SELECT count(*) FROM people),
			(SELECT count(*) FROM people WHERE home_id IS NULL), (SELECT count(*) FROM shops), (SELECT count(*) FROM trees)`).
			Scan(&h.buildings, &h.people, &h.homeless, &h.shops, &h.trees); err != nil {
			return err
		}
		if h.buildings > ruined {
			*ruinedSince = time.Time{}
		} else if ruinedSince.IsZero() {
			*ruinedSince = time.Now()
		}
		inShock := !ruinedSince.IsZero() && time.Since(*ruinedSince) < shock
		e := choose(r, h, inShock)
		if err := e.do(ctx, tx, r); err != nil {
			return err
		}
		// Sign it. This is how the page tells ordinary life from something done by
		// a visitor, who should be offered an undo.
		_, err := tx.Exec(ctx, "SELECT pg_logical_emit_message(true, 'undo-town', $1)", Signature)
		return err
	})
}

// choose picks an event at random, following the weights.
func choose(r *rand.Rand, h headcount, inShock bool) event {
	weight := func(e event) int {
		if inShock && e.name == "a house is built" {
			return 0
		}
		return e.weight(h)
	}
	total := 0
	for _, e := range events {
		total += weight(e)
	}
	n := r.IntN(total)
	for _, e := range events {
		if n -= weight(e); n < 0 {
			return e
		}
	}
	panic("unreachable: the weights add up")
}
