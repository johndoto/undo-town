package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"undo-town/internal/demo"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
	"undo-town/internal/web"
)

// The demo image keeps everything under one folder (DEMO_HOME, /town):
//
//	fresh/pg, fresh/history   the town baked into the image, never changed
//	live/pg, live/history     the running town, a copy of fresh
//	run/                      Postgres's Unix socket; it listens nowhere else
const recorderAddr = "127.0.0.1:8091" // inside the container only; the gate is in front

func demoPaths() (home, fresh, live, socket string) {
	home = env("DEMO_HOME", "/town")
	return home, filepath.Join(home, "fresh"), filepath.Join(home, "live"), filepath.Join(home, "run")
}

// socketURL reaches Postgres through its Unix socket, with no password: the
// socket is only there inside the container.
func socketURL(socket string) string {
	return "postgres://town@/town?host=" + url.QueryEscape(socket)
}

// runDemo is process 1 of the demo image. It copies the baked town if there is
// no live one yet, opens the front door, and supervises Postgres, the recorder
// and the townsfolk.
func runDemo(ctx context.Context, log *slog.Logger) error {
	_, fresh, live, socket := demoPaths()
	began := time.Now()
	if _, err := os.Stat(live); errors.Is(err, fs.ErrNotExist) {
		// cp keeps owners and modes, and Postgres insists on its own.
		tmp := live + ".copying"
		os.RemoveAll(tmp)
		if out, err := exec.Command("cp", "-a", fresh, tmp).CombinedOutput(); err != nil {
			return fmt.Errorf("copying the baked town: %v: %s", err, out)
		}
		if err := os.Rename(tmp, live); err != nil {
			return err
		}
		log.Info("copied the baked town", "took", time.Since(began).Round(time.Millisecond))
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}
	dbURL := socketURL(socket)
	childEnv := append(os.Environ(),
		"DATABASE_URL="+dbURL,
		"HISTORY_DIR="+filepath.Join(live, "history"),
		"ADDR="+recorderAddr,
	)
	gate := demo.NewGate(&url.URL{Scheme: "http", Host: recorderAddr})
	addr := ":" + env("PORT", "8080")

	var wasOK bool
	sup := &demo.Supervisor{
		Log:   log,
		Grace: 4 * time.Second, // Docker gives 10s in all
		Health: func(ok bool, why string) {
			gate.SetReady(ok, why)
			if ok != wasOK {
				wasOK = ok
				if ok {
					log.Info("the town is live", "after", time.Since(began).Round(time.Millisecond))
				} else {
					log.Warn("the town isn't live", "reason", why)
				}
			}
		},
		Children: []demo.Child{
			{
				Name:  "postgres",
				Start: demo.Command(childEnv, "postgres", "-D", filepath.Join(live, "pg")),
				Stop:  syscall.SIGINT, // "fast" shutdown: end sessions, write a checkpoint
				Ready: demo.PostgresReady(filepath.Join(live, "pg")),
			},
			{
				Name:  "recorder",
				Start: demo.Command(childEnv, self, "record"),
				Stop:  syscall.SIGTERM,
				Ready: httpReady("http://" + recorderAddr + "/healthz"),
			},
			{
				Name:  "townsfolk",
				Start: demo.Command(childEnv, self, "simulate"),
				Stop:  syscall.SIGTERM,
			},
		},
	}
	// The front door closes when ctx ends, or at once if the port is taken.
	// Either way everything is then stopped in order, and only after that does
	// this (process 1) end: its end would kill Postgres mid-step.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	supervised := make(chan error, 1)
	go func() { supervised <- sup.Run(ctx) }()
	log.Info("the front door is open", "address", addr)
	err = web.Serve(ctx, addr, gate)
	cancel()
	if serr := <-supervised; err == nil {
		err = serr
	}
	return err
}

func httpReady(u string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return errors.New(res.Status)
		}
		return nil
	}
}

// bake runs once while the demo image is built, with Postgres started by
// demo/bake.sh. It founds the town and lets the recorder make its slot and its
// first snapshot, so a container started from the image only has to carry on.
func bake(ctx context.Context, log *slog.Logger) error {
	dbURL := os.Getenv("DATABASE_URL")
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		return err
	}
	if _, err := town.Found(ctx, conn); err != nil {
		return err
	}
	conn.Close(ctx)

	store, err := history.Open(env("HISTORY_DIR", "history-data"), history.Options{Everyday: town.Signature})
	if err != nil {
		return err
	}
	defer store.Close()
	rec := recorder.New(dbURL, store, log)
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- rec.Run(ctx) }()
	for rec.Status().State != "recording" {
		select {
		case err := <-stopped:
			return fmt.Errorf("the recorder stopped before it was recording: %v", err)
		case <-ctx.Done():
			return errors.New("the recorder didn't start recording within a minute")
		case <-time.After(50 * time.Millisecond):
		}
	}
	cancel()
	if err := <-stopped; err != nil {
		return err
	}
	log.Info("baked the town", "records", store.Last())
	return nil
}
