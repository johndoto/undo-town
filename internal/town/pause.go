package town

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The townsfolk can be told to stop and to go on. The switch is kept in the
// database, so that it holds for every page and survives restarts, but outside the
// town: in a schema of the townsfolk's own. The recorder only follows the tables in
// "public", so flipping the switch never shows up in the history as a change.
//
// Every row of townsfolk.pauses is one stretch of quiet. The one without an end is
// going on now.
const switchSchema = `
CREATE SCHEMA IF NOT EXISTS townsfolk;
CREATE TABLE IF NOT EXISTS townsfolk.pauses (
    began timestamptz PRIMARY KEY,
    ended timestamptz CHECK (ended >= began)
);
CREATE UNIQUE INDEX IF NOT EXISTS pauses_one_at_a_time ON townsfolk.pauses ((true)) WHERE ended IS NULL;
`

// busy is the advisory lock that makes Pause watertight. Every townsfolk
// transaction holds it shared from its first statement to its commit. Pause takes it
// alone, so it waits for whatever the townsfolk are halfway through, and no
// townsfolk transaction can begin its check until the pause is committed. So every
// change of theirs is committed either before a pause begins or after it ends.
const busy = int64(0x75_6e_64_6f_74_77_6e) // "undotwn"

// ErrPaused is what a townsfolk transaction ends with while they are paused.
var ErrPaused = errors.New("the townsfolk are paused")

// Stretch is one pause. To is zero while it goes on.
type Stretch struct{ From, To time.Time }

// beginner is a connection, a pool or a transaction.
type beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PrepareSwitch makes the table for the switch, if it isn't there yet. Both the
// townsfolk and the recorder call it, maybe at the same moment: Postgres's IF NOT
// EXISTS can still collide then, so that is tried again.
func PrepareSwitch(ctx context.Context, db beginner) error {
	var err error
	for range 3 {
		if err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, switchSchema)
			return err
		}); !collided(err) {
			return err
		}
	}
	return err
}

func collided(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "23505" || pe.Code == "42P07" || pe.Code == "42P06")
}

// Pause stops the townsfolk. It returns once nothing of theirs can be committed any
// more, with the time the pause began. If they were paused already, nothing changes.
func Pause(ctx context.Context, db beginner) (time.Time, error) {
	if err := PrepareSwitch(ctx, db); err != nil {
		return time.Time{}, err
	}
	var began time.Time
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		// A townsfolk transaction may be waiting for a lock of somebody else's.
		// Don't hang the page on that.
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, busy); err != nil {
			return err
		}
		// clock_timestamp, not now(): the time after the townsfolk have finished.
		if _, err := tx.Exec(ctx, `INSERT INTO townsfolk.pauses (began) SELECT clock_timestamp()
			WHERE NOT EXISTS (SELECT FROM townsfolk.pauses WHERE ended IS NULL)`); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT began FROM townsfolk.pauses WHERE ended IS NULL`).Scan(&began)
	})
	return began.UTC(), err
}

// Resume lets the townsfolk go on. If they weren't paused, nothing changes.
func Resume(ctx context.Context, db beginner) error {
	if err := PrepareSwitch(ctx, db); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE townsfolk.pauses SET ended = clock_timestamp() WHERE ended IS NULL`)
		return err
	})
}

// Pauses lists the newest stretches of quiet, at most limit, oldest first. A
// database where the switch was never made has none.
func Pauses(ctx context.Context, db beginner, limit int) ([]Stretch, error) {
	var out []Stretch
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass('townsfolk.pauses') IS NOT NULL`).Scan(&exists); err != nil || !exists {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT began, ended FROM townsfolk.pauses ORDER BY began DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var s Stretch
			var to *time.Time
			if err := rows.Scan(&s.From, &to); err != nil {
				return err
			}
			s.From = s.From.UTC()
			if to != nil {
				s.To = to.UTC()
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, err
}

// awake is the first thing in every townsfolk transaction. It takes the shared
// lock first and looks at the switch only after that, in a statement of its own:
// a statement sees the database as it was when the statement began, so looking in
// the same statement could miss a pause committed while it waited for the lock.
func awake(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, busy); err != nil {
		return err
	}
	var paused bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM townsfolk.pauses WHERE ended IS NULL)`).Scan(&paused); err != nil {
		return err
	}
	if paused {
		return ErrPaused
	}
	return nil
}
