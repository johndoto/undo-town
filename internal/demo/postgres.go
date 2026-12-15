package demo

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// PostgresReady reads the status Postgres keeps on line 8 of postmaster.pid in
// its data folder: "starting", "ready" or "stopping". pg_ctl -w waits the same
// way. Unlike trying to connect, it costs nothing and fills no log with
// "the database system is starting up".
//
// Like pg_ctl, it only believes a file whose line 1 is the pid of the
// postmaster just started (pid). A file left by an earlier run that ended
// uncleanly says "ready" too, and believing it would start the recorder while
// Postgres hasn't even begun.
func PostgresReady(dataDir string) func(ctx context.Context, pid int) error {
	return func(_ context.Context, pid int) error {
		b, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid"))
		if err != nil {
			return err
		}
		lines := strings.Split(string(b), "\n")
		if got, err := strconv.Atoi(strings.TrimSpace(lines[0])); err != nil || got != pid {
			return fmt.Errorf("postgres is starting (postmaster.pid is from another run, pid %q)", strings.TrimSpace(lines[0]))
		}
		if len(lines) < 8 {
			return errors.New("postgres is starting")
		}
		if s := strings.TrimSpace(lines[7]); s != "ready" {
			return errors.New("postgres is " + s)
		}
		return nil
	}
}

// ClearPostgresLocks deletes the lock files a postmaster leaves when it doesn't
// end cleanly: postmaster.pid in its data folder and .s.PGSQL.<port>.lock
// beside its socket. Postgres refuses to start while the pid written in either
// belongs to a running process, whatever that process is. Only call it when
// no Postgres can be running on this data, as when the container has just
// started.
func ClearPostgresLocks(dataDir, socketDir string) error {
	locks, err := filepath.Glob(filepath.Join(socketDir, ".s.PGSQL.*.lock"))
	if err != nil {
		return err
	}
	locks = append(locks, filepath.Join(dataDir, "postmaster.pid"))
	for _, f := range locks {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
