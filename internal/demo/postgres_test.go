package demo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// What Postgres 18 writes: pid, data folder, start time, port, socket folder,
// listen address, shared memory key, status.
const pidHead = "/town/live/pg\n1765726816\n5432\n/town/run\n\n  1234567     0\n"

func writePidFile(t *testing.T, dir, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "postmaster.pid"), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresReadyReadsThePidFile(t *testing.T) {
	dir := t.TempDir()
	ready := PostgresReady(dir)
	ctx := context.Background()
	if ready(ctx, 14) == nil {
		t.Fatal("ready without a postmaster.pid")
	}
	head := "14\n" + pidHead
	writePidFile(t, dir, head) // no status yet
	if ready(ctx, 14) == nil {
		t.Error("ready before the status line")
	}
	writePidFile(t, dir, head+"starting\n")
	if ready(ctx, 14) == nil {
		t.Error("ready while starting")
	}
	writePidFile(t, dir, head+"ready   \n")
	if err := ready(ctx, 14); err != nil {
		t.Errorf("not ready when it says ready: %v", err)
	}
	writePidFile(t, dir, head+"stopping\n")
	if ready(ctx, 14) == nil {
		t.Error("ready while stopping")
	}
}

// A container killed outright leaves postmaster.pid saying "ready". Started
// again, the postmaster we just started (pid 31) hasn't written its own yet.
// Taking the old file at its word started the recorder at once, and the
// recorder could then get pid 13, the one in the file, so every later Postgres
// start refused ("Is another postmaster (PID 13) running?").
func TestPostgresReadyIgnoresAPidFileFromAnEarlierRun(t *testing.T) {
	dir := t.TempDir()
	ready := PostgresReady(dir)
	writePidFile(t, dir, "13\n"+pidHead+"ready   \n")
	if ready(context.Background(), 31) == nil {
		t.Fatal("ready from a pid file another postmaster left")
	}
	writePidFile(t, dir, "garbage\n")
	if ready(context.Background(), 31) == nil {
		t.Fatal("ready from a pid file with no pid")
	}
	writePidFile(t, dir, "31\n"+pidHead+"ready   \n")
	if err := ready(context.Background(), 31); err != nil {
		t.Errorf("not ready once our own postmaster says so: %v", err)
	}
}

func TestClearPostgresLocksRemovesWhatAnUncleanStopLeft(t *testing.T) {
	data, run := t.TempDir(), t.TempDir()
	writePidFile(t, data, "13\n"+pidHead+"ready   \n")
	keep := []string{
		filepath.Join(data, "PG_VERSION"),
		filepath.Join(run, ".s.PGSQL.5432"), // the socket itself: Postgres replaces it
	}
	for _, f := range append(keep, filepath.Join(run, ".s.PGSQL.5432.lock")) {
		if err := os.WriteFile(f, []byte("13\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ClearPostgresLocks(data, run); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(data, "postmaster.pid"), filepath.Join(run, ".s.PGSQL.5432.lock")} {
		if _, err := os.Stat(f); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there (%v)", filepath.Base(f), err)
		}
	}
	for _, f := range keep {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s was removed too: %v", filepath.Base(f), err)
		}
	}
	// A clean stop leaves nothing to clear, and that is fine.
	if err := ClearPostgresLocks(data, run); err != nil {
		t.Errorf("nothing to clear: %v", err)
	}
}
