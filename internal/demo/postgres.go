package demo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// PostgresReady reads the status Postgres keeps on line 8 of postmaster.pid in
// its data folder: "starting", "ready" or "stopping". pg_ctl -w waits the same
// way. Unlike trying to connect, it costs nothing and fills no log with
// "the database system is starting up".
func PostgresReady(dataDir string) func(context.Context) error {
	return func(context.Context) error {
		b, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid"))
		if err != nil {
			return err
		}
		lines := strings.Split(string(b), "\n")
		if len(lines) < 8 {
			return errors.New("postgres is starting")
		}
		if s := strings.TrimSpace(lines[7]); s != "ready" {
			return errors.New("postgres is " + s)
		}
		return nil
	}
}
