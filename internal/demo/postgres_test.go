package demo

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPostgresReadyReadsThePidFile(t *testing.T) {
	dir := t.TempDir()
	ready := PostgresReady(dir)
	if ready(context.Background()) == nil {
		t.Fatal("ready without a postmaster.pid")
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "postmaster.pid"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// What Postgres 18 writes: pid, data folder, start time, port, socket
	// folder, listen address, shared memory key, status.
	head := "14\n/town/live/pg\n1765726816\n5432\n/town/run\n\n  1234567     0\n"
	write(head) // no status yet
	if ready(context.Background()) == nil {
		t.Error("ready before the status line")
	}
	write(head + "starting\n")
	if ready(context.Background()) == nil {
		t.Error("ready while starting")
	}
	write(head + "ready   \n")
	if err := ready(context.Background()); err != nil {
		t.Errorf("not ready when it says ready: %v", err)
	}
	write(head + "stopping\n")
	if ready(context.Background()) == nil {
		t.Error("ready while stopping")
	}
}
