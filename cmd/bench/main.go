// Command bench proves and measures the recorder. It needs a Postgres of its own,
// because it throws away whatever is in it:
//
//	docker compose -f compose.bench.yaml run --rm crash     # kill it, over and over
//	docker compose -f compose.bench.yaml run --rm measure   # how fast, how small
//	docker compose -f compose.bench.yaml down -v
//
// Both write what they found to bench/results, as Markdown for people and JSON
// for programs.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

const usage = `bench proves and measures the recorder, against a database it may wipe:

  crash     kill the recorder again and again while writers are busy, then check
            that every committed transaction was stored exactly once
  measure   changes per second, commit-to-capture delay, rewind times and disk use

Settings come from the environment: DATABASE_URL, HISTORY_ROOT (where to put
history files while running), MACHINE (what to call this computer in the results).
Try -h after a command for its options.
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
	case "crash":
		err = crash(ctx, log, os.Args[2:])
	case "measure":
		err = measure(ctx, log, os.Args[2:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Error("failed", "reason", err)
		os.Exit(1)
	}
}

func env(name, otherwise string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return otherwise
}

// Machine describes where a run happened, without saying whose computer it was.
type Machine struct {
	Name     string `json:"name"`
	CPUs     int    `json:"cpus"`
	OS       string `json:"os"`
	Go       string `json:"go"`
	Postgres string `json:"postgres"`
}

func machine(ctx context.Context, url string) Machine {
	m := Machine{Name: env("MACHINE", "unknown"), CPUs: runtime.NumCPU(), OS: runtime.GOOS + "/" + runtime.GOARCH, Go: runtime.Version()}
	if conn, err := pgx.Connect(ctx, url); err == nil {
		conn.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&m.Postgres)
		conn.Close(ctx)
	}
	return m
}

func (m Machine) line() string {
	return fmt.Sprintf("%s, %d CPUs visible to Docker, %s, Go %s, Postgres %s", m.Name, m.CPUs, m.OS, strings.TrimPrefix(m.Go, "go"), m.Postgres)
}

// newRun makes an empty folder for the history files of one run.
func newRun(prefix string) (string, func(), error) {
	root := env("HISTORY_ROOT", os.TempDir())
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(root, prefix)
	if err != nil {
		return "", nil, err
	}
	return dir, func() { os.RemoveAll(dir) }, nil
}

// save writes a result as JSON and as Markdown into the folder out.
func save(out, name string, result any, markdown string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, name+".json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, name+".md"), []byte(markdown), 0o644)
}

// dirSize adds up the sizes of the files in dir.
func dirSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err == nil {
			n += fi.Size()
		}
		return err
	})
	return n, err
}

func stamp() string { return time.Now().UTC().Format("2006-01-02 15:04 UTC") }
