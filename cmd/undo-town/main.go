// Undo Town records every change to a Postgres database and can play it back.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/basepath"
	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
	"undo-town/internal/web"
)

const usage = `undo-town has a few commands:

  record     follow the database's change feed, keep the history, serve the page
  simulate   build the town if there isn't one, and keep it lively
  history    print the history files as text (try -v)
  health     check that the page answers, for Docker
  demo       the one-container demo: Postgres, recorder and townsfolk under
             a small supervisor, behind a front door with /healthz
  bake       found the town and its history while the demo image is built

Settings come from the environment: DATABASE_URL, HISTORY_DIR, ADDR, TOWN_RATE,
PUBLIC_MODE, BEHIND_PROXY, STREAM_IDLE, IDLE_PAUSE (see README: "Public mode"),
BASE_PATH (README: "Under a base path"), and for the demo PORT, DEMO_HOME,
RESET_EVERY and RESET_HISTORY_MB.
`

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "record":
		err = record(ctx, log)
	case "simulate":
		err = simulate(ctx, log)
	case "history":
		err = printHistory(os.Args[2:])
	case "health":
		err = health()
	case "demo":
		err = runDemo(ctx, log)
	case "bake":
		err = bake(ctx, log)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Error("stopped", "reason", err)
		os.Exit(1)
	}
}

func env(name, otherwise string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return otherwise
}

func record(ctx context.Context, log *slog.Logger) error {
	// Off unless PUBLIC_MODE says so. See internal/web/public.go.
	public, err := web.PublicFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	// The path the page lives under, such as /undo-town/. Unset: /.
	base, err := basepath.Parse(os.Getenv("BASE_PATH"))
	if err != nil {
		return err
	}
	store, err := history.Open(env("HISTORY_DIR", "history-data"), history.Options{Everyday: town.Signature})
	if err != nil {
		return err
	}
	defer store.Close()
	if n := store.CutOff(); n > 0 {
		log.Warn("cut off a half-written record at the end of the history; Postgres will send it again", "bytes", n)
	}
	rec := recorder.New(os.Getenv("DATABASE_URL"), store, log)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	recorded := make(chan struct{})
	go func() {
		defer close(recorded)
		if err := rec.Run(ctx); err != nil {
			cancel(err) // the history can't be written, so don't pretend otherwise
		}
	}()
	addr := env("ADDR", "127.0.0.1:8090")
	log.Info("the page is served", "address", addr, "under", base)
	srv := web.New(store, rec, os.Getenv("DATABASE_URL"), log)
	if h := os.Getenv("PSQL_HINT"); h != "" {
		srv.PSQLHint = h
	}
	srv.GoPublic(public)
	srv.Base = base
	if public.On {
		log.Info("public mode: any host name, no /metrics, rows capped, POSTs rate-limited", "behind proxy", public.BehindProxy, "most rows", public.MaxRows, "townsfolk doze after", public.IdlePause)
		go srv.WatchForVisitors(ctx)
	}
	err = web.Serve(ctx, addr, srv.Handler(), public)
	cancel(nil)
	<-recorded
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

func simulate(ctx context.Context, log *slog.Logger) error {
	rate, err := strconv.ParseFloat(env("TOWN_RATE", "1"), 64)
	if err != nil {
		return fmt.Errorf("TOWN_RATE should be a number of transactions per second: %w", err)
	}
	url := os.Getenv("DATABASE_URL")
	for {
		conn, err := pgx.Connect(ctx, url)
		if err == nil {
			built, ferr := town.Found(ctx, conn)
			conn.Close(ctx)
			if err = ferr; err == nil {
				log.Info("the town is ready", "new", built, "rate", rate)
				break
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		log.Warn("can't reach the town yet, will try again", "reason", err)
		time.Sleep(time.Second)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	town.Live(ctx, pool, rate, log)
	return nil
}

// printHistory shows what is in the files, without the database or the page.
func printHistory(args []string) error {
	f := flag.NewFlagSet("history", flag.ExitOnError)
	last := f.Int("last", 20, "how many records to show, or 0 for all")
	verbose := f.Bool("v", false, "also show each change with its values")
	f.Parse(args)
	store, err := history.Open(env("HISTORY_DIR", "history-data"), history.Options{ReadOnly: true})
	if err != nil {
		return err
	}
	defer store.Close()
	from := uint64(1)
	if n := store.Last(); *last > 0 && n > uint64(*last) {
		from = n - uint64(*last) + 1
	}
	err = store.Range(from, store.Last(), func(r *history.Record) error {
		tables := store.Tables(r.Seq)
		text := describe.Text(r, describe.Lookup{Table: func(n string) *history.Table { return tables[n] }})
		if r.Kind == history.Position {
			text = "(read this far, nothing for us)"
		}
		fmt.Printf("#%-7d %s  %X/%08X  %s\n", r.Seq, r.Time.Format("2006-01-02 15:04:05.000"), r.LSN>>32, uint32(r.LSN), text)
		if *verbose {
			for _, c := range r.Changes {
				fmt.Printf("           %-8s %s\n", c.Op, c.Table)
				printRow("before", tables[c.Table], c.Old)
				printRow("after ", tables[c.Table], c.New)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	st := store.Stats()
	fmt.Printf("\n%d records in %d files (%d bytes), %d snapshots (%d bytes). All checksums are right.\n",
		st.Records, st.Segments, st.LogBytes, st.Snapshots, st.SnapBytes)
	return nil
}

func printRow(what string, t *history.Table, row history.Row) {
	if row == nil || t == nil {
		return
	}
	fmt.Printf("             %s", what)
	for i, v := range row {
		if v.Null {
			fmt.Printf("  %s=NULL", t.Columns[i].Name)
		} else {
			fmt.Printf("  %s=%q", t.Columns[i].Name, v.Text)
		}
	}
	fmt.Println()
}

func health() error {
	c := http.Client{Timeout: 2 * time.Second}
	base, err := basepath.Parse(os.Getenv("BASE_PATH"))
	if err != nil {
		return err
	}
	// In the demo image the front door on PORT answers, with /healthz.
	u := "http://127.0.0.1:8090" + base + "api/history?limit=1"
	if p := os.Getenv("PORT"); p != "" {
		u = "http://127.0.0.1:" + p + base + "healthz"
	}
	res, err := c.Get(u)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}
	return nil
}
