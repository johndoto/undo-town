//go:build integration

package town_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

// freshTown drops whatever is there and founds the town again.
func freshTown(t *testing.T, ctx context.Context) *pgx.Conn {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Fatal("DATABASE_URL is not set")
	}
	conn, err := recorder.Connect(ctx, url, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	for _, q := range []string{
		`SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots`,
		`DROP PUBLICATION IF EXISTS ` + recorder.Publication,
		`DROP SCHEMA IF EXISTS townsfolk CASCADE`,
		`DROP SCHEMA public CASCADE`,
		`CREATE SCHEMA public`,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := town.Found(ctx, conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

// everything reads every row of the town's tables as text, by table and id.
func everything(t *testing.T, ctx context.Context, conn *pgx.Conn) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, table := range []string{"buildings", "shops", "people", "trees"} {
		rows, err := conn.Query(ctx, fmt.Sprintf("SELECT id::text, t::text FROM %s t", table))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, row string
			if err := rows.Scan(&id, &row); err != nil {
				t.Fatal(err)
			}
			out[table+" "+id] = row
		}
		if rows.Err() != nil {
			t.Fatal(rows.Err())
		}
	}
	return out
}

func changed(a, b map[string]string) (n int64) {
	for k, v := range a {
		if b[k] != v {
			n++
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			n++
		}
	}
	return n
}

// Each disaster's reach is at least what it really changes, so a cap on the
// reach is a cap on the disaster. And a disaster over the cap changes nothing.
func TestDisastersStayWithinTheirReach(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, d := range town.Disasters {
		conn := freshTown(t, ctx)
		var reach int64
		if err := conn.QueryRow(ctx, d.Reach).Scan(&reach); err != nil {
			t.Fatalf("%s: %v", d.ID, err)
		}
		before := everything(t, ctx, conn)

		_, err := town.StrikeWithin(ctx, conn, d.ID, reach-1)
		var big town.TooBig
		if !errors.As(err, &big) || big.Rows != reach || big.Max != reach-1 {
			t.Errorf("%s: one row over the cap gave %v", d.ID, err)
		}
		if n := changed(before, everything(t, ctx, conn)); n != 0 {
			t.Errorf("%s was refused, but %d rows changed", d.ID, n)
		}

		if _, err := town.StrikeWithin(ctx, conn, d.ID, reach); err != nil {
			t.Fatalf("%s at its own reach: %v", d.ID, err)
		}
		n := changed(before, everything(t, ctx, conn))
		if n == 0 || n > reach {
			t.Errorf("%s changed %d rows, but said it would reach at most %d", d.ID, n, reach)
		}
		if reach > 2000 {
			t.Errorf("%s reaches %d rows in a fresh town, more than the public demo allows", d.ID, reach)
		}
		t.Logf("%s: reach %d, changed %d", d.ID, reach, n)
	}
	conn := freshTown(t, ctx)
	if _, err := town.StrikeWithin(ctx, conn, "DROP TABLE buildings", 2000); !errors.Is(err, town.ErrNoSuchDisaster) {
		t.Errorf("an unknown disaster gave %v", err)
	}
	var tables int
	conn.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = ANY('{buildings,shops,people,trees,roads}')`).Scan(&tables)
	if tables != 5 {
		t.Errorf("%d of the town's tables are left", tables)
	}
}
