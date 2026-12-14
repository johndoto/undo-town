package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/bench"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
	"undo-town/internal/web"
)

// Phase is one stretch of writing at one rate.
type Phase struct {
	Name          string          `json:"name"`
	AskedPerSec   float64         `json:"asked_per_second"` // 0: as fast as the writers can
	Seconds       float64         `json:"seconds"`          // from the first write until the last one was on disk
	Txns          int             `json:"txns"`
	Changes       int             `json:"changes"`
	TxnsPerSec    float64         `json:"txns_per_second"`
	ChangesPerSec float64         `json:"changes_per_second"`
	Delay         bench.Durations `json:"delay"`  // commit in Postgres to safely on disk and readable
	Commit        bench.Durations `json:"commit"` // how long COMMIT took to answer, for comparison
}

// MeasureResult is what one measuring run found.
type MeasureResult struct {
	When    string  `json:"when"`
	Machine Machine `json:"machine"`
	Writers int     `json:"writers"`
	Phases  []Phase `json:"phases"`

	Records       uint64  `json:"records"`
	Changes       int     `json:"changes"`
	LogBytes      int64   `json:"log_bytes"`
	SnapBytes     int64   `json:"snapshot_bytes"`
	Snapshots     int     `json:"snapshots"`
	DiskBytes     int64   `json:"disk_bytes"` // everything in the history folder
	PerMillion    float64 `json:"disk_bytes_per_million_changes"`
	LogPerMillion float64 `json:"log_bytes_per_million_changes"`

	Rewind      bench.Durations `json:"rewind"`       // GET /api/state?at=, at random moments
	RewindBytes int64           `json:"rewind_bytes"` // average answer size
	RowStory    bench.Durations `json:"row_story"`    // GET /api/row for a busy row
	RowChanges  int             `json:"row_changes"`  // changes to each person, on average

	Open     time.Duration `json:"open_ns"`   // history.Open of the whole history
	OpenHeap int64         `json:"open_heap"` // memory it holds once open
	TownRows int           `json:"town_rows"` // rows in the town at the end
}

// watcher reads every record as soon as it is on disk, and notes how long ago it
// was committed. Postgres and this program run on the same machine (in Docker,
// the same Linux kernel), so their clocks are the same clock.
type watcher struct {
	store *history.Store

	mu      sync.Mutex
	delays  []time.Duration
	txns    int
	changes int
	last    time.Time // when the newest record was seen
	total   int       // changes ever seen
	people  int       // changes to people ever seen
}

func (w *watcher) run(ctx context.Context) {
	seen := w.store.Last()
	for ctx.Err() == nil {
		changed := w.store.Changed()
		if last := w.store.Last(); last > seen {
			now := time.Now()
			w.store.Range(seen+1, last, func(r *history.Record) error {
				if r.Kind != history.Txn {
					return nil
				}
				w.mu.Lock()
				w.delays = append(w.delays, max(now.Sub(r.Time), 0))
				w.txns++
				w.changes += len(r.Changes)
				w.total += len(r.Changes)
				for _, c := range r.Changes {
					if c.Table == "people" {
						w.people++
					}
				}
				w.last = now
				w.mu.Unlock()
				return nil
			})
			seen = last
			continue
		}
		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

// take returns what was seen since the last call, and starts again.
func (w *watcher) take() (delays []time.Duration, txns, changes int, last time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delays, txns, changes, last = w.delays, w.txns, w.changes, w.last
	w.delays, w.txns, w.changes = nil, 0, 0
	return
}

func (w *watcher) seenChanges() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.total
}

func measure(ctx context.Context, log *slog.Logger, args []string) error {
	f := flag.NewFlagSet("measure", flag.ExitOnError)
	target := f.Int("changes", 1_000_000, "row changes to record in all")
	writers := f.Int("writers", 8, "connections writing")
	steady := f.String("steady", "100,1000", "transactions per second for the steady phases")
	steadyFor := f.Duration("steady-for", 20*time.Second, "how long each steady phase lasts")
	rewinds := f.Int("rewinds", 1000, "past moments to rebuild")
	out := f.String("out", "bench/results", "folder for the results")
	f.Parse(args)
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is not set")
	}

	log.Info("building a fresh town")
	if err := bench.Reset(ctx, url); err != nil {
		return err
	}
	dir, clean, err := newRun("measure-")
	if err != nil {
		return err
	}
	defer clean()
	res := MeasureResult{When: stamp(), Machine: machine(ctx, url), Writers: *writers}

	// The recorder runs inside this program, just as it does in the real one,
	// with the same settings.
	store, err := history.Open(dir, history.Options{Everyday: town.Signature})
	if err != nil {
		return err
	}
	rec := recorder.New(url, store, log.With("part", "recorder"))
	rctx, stopRecorder := context.WithCancel(ctx)
	defer stopRecorder()
	recording := make(chan error, 1)
	go func() { recording <- rec.Run(rctx) }()
	for rec.Status().State != "recording" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	w := &watcher{store: store}
	wctx, stopWatching := context.WithCancel(ctx)
	defer stopWatching()
	go w.run(wctx)

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	ws, err := bench.Writers(ctx, pool, *writers)
	if err != nil {
		return err
	}

	// phase writes at a rate until enough is done, then waits for the recorder to
	// have all of it.
	phase := func(name string, rate float64, enough func(time.Duration) bool) (Phase, error) {
		log.Info("writing", "phase", name)
		begun := time.Now()
		load := writePhase(ctx, ws, rate, enough, func(ctx context.Context, wr *bench.Writer) (int, bench.Outcome, time.Duration) {
			rows, how, _ := wr.Do(ctx, town.Signature)
			return rows, how, wr.LastCommit
		})
		// Wait until the recorder has everything the writers committed.
		for end := time.Now().Add(2 * time.Minute); ; {
			w.mu.Lock()
			seen := w.changes
			w.mu.Unlock()
			if seen >= load.changes {
				break
			}
			if time.Now().After(end) || ctx.Err() != nil {
				return Phase{}, fmt.Errorf("the recorder didn't catch up in phase %q: the writers committed %d changes, it has %d (%d COMMITs got no answer)",
					name, load.changes, seen, load.unsure)
			}
			time.Sleep(5 * time.Millisecond)
		}
		delays, n, ch, last := w.take()
		p := Phase{Name: name, AskedPerSec: rate, Seconds: last.Sub(begun).Seconds(), Txns: n, Changes: ch, Delay: bench.Spread(delays), Commit: bench.Spread(load.commits)}
		p.TxnsPerSec, p.ChangesPerSec = float64(n)/p.Seconds, float64(ch)/p.Seconds
		log.Info("phase done", "phase", name, "txns", n, "changes", ch, "changes/s", int(p.ChangesPerSec),
			"delay p50", p.Delay.P50, "delay p99", p.Delay.P99, "commit p99", p.Commit.P99, "refused", load.refused, "unanswered", load.unsure)
		return p, nil
	}

	for _, s := range strings.Split(*steady, ",") {
		rate, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return fmt.Errorf("-steady: %w", err)
		}
		p, err := phase(fmt.Sprintf("steady, %.0f transactions a second", rate), rate, func(d time.Duration) bool { return d >= *steadyFor })
		if err != nil {
			return err
		}
		res.Phases = append(res.Phases, p)
	}
	p, err := phase("as fast as the writers can", 0, func(time.Duration) bool { return w.seenChanges() >= *target })
	if err != nil {
		return err
	}
	res.Phases = append(res.Phases, p)

	// Disk use, for everything recorded.
	st := store.Stats()
	res.Records, res.Changes = st.Records, w.seenChanges()
	res.LogBytes, res.SnapBytes, res.Snapshots = st.LogBytes, st.SnapBytes, st.Snapshots
	if res.DiskBytes, err = dirSize(dir); err != nil {
		return err
	}
	res.PerMillion = bench.PerMillion(float64(res.DiskBytes), uint64(res.Changes))
	res.LogPerMillion = bench.PerMillion(float64(res.LogBytes), uint64(res.Changes))
	store.View(func(s *history.State) { res.TownRows = s.RowCount() })

	// Rewinds, the way the page asks for them: over HTTP, answer and all.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: web.New(store, rec, url, log).Handler()}
	go srv.Serve(ln)
	defer srv.Close()
	base := "http://" + ln.Addr().String()
	from, to := store.TimeOf(1).UnixMilli(), store.TimeOf(store.Last()).UnixMilli()
	log.Info("rewinding to random moments", "count", *rewinds, "records", res.Records)
	var times []time.Duration
	var bytes int64
	for range *rewinds {
		at := from + rand.Int64N(to-from+1)
		took, n, err := get(ctx, fmt.Sprintf("%s/api/state?at=%d", base, at))
		if err != nil {
			return err
		}
		times = append(times, took)
		bytes += n
	}
	res.Rewind = bench.Spread(times)
	res.RewindBytes = bytes / int64(max(len(times), 1))

	// The story of one person, who has changed mood thousands of times.
	var people []string
	store.View(func(s *history.State) {
		for _, row := range s.Tables["people"].Rows {
			people = append(people, row[0].Text)
		}
	})
	times = times[:0]
	for i := range 100 {
		took, _, err := get(ctx, fmt.Sprintf("%s/api/row?table=people&key=%s", base, people[i%len(people)]))
		if err != nil {
			return err
		}
		times = append(times, took)
	}
	res.RowStory = bench.Spread(times)
	w.mu.Lock()
	res.RowChanges = w.people / len(people)
	w.mu.Unlock()
	srv.Close()

	// Opening: every file is read and checked, so this grows with the history.
	stopRecorder()
	if err := <-recording; err != nil {
		return err
	}
	stopWatching()
	store.Close()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	begun := time.Now()
	again, err := history.Open(dir, history.Options{Everyday: town.Signature})
	if err != nil {
		return err
	}
	res.Open = time.Since(begun)
	runtime.GC()
	runtime.ReadMemStats(&after)
	res.OpenHeap = int64(after.HeapAlloc) - int64(before.HeapAlloc)
	runtime.KeepAlive(again)
	again.Close()

	if err := save(*out, "measure", res, res.markdown()); err != nil {
		return err
	}
	fmt.Print(res.markdown())
	return nil
}

// phaseLoad is what the writers did in one phase.
type phaseLoad struct {
	txns, changes int // committed: the recorder must end up with all of these
	unsure        int // COMMIT sent and no answer came: they may be there or not
	refused       int // rolled back, other than because ctx ended
	commits       []time.Duration
}

// writePhase has the writers do transactions at rate until enough says the phase
// is over. Ending the phase only stops new transactions from starting: one that
// has begun is let finish, so that its COMMIT gets an answer. (Cancelling it would
// leave the COMMIT unanswered, and then nobody knows whether it happened.) Only
// ctx ending cuts a transaction short.
//
// Transactions whose COMMIT got no answer anyway are counted apart and left out
// of changes, because the recorder can't be made to wait for something that
// perhaps never happened.
func writePhase(ctx context.Context, ws []*bench.Writer, rate float64, enough func(time.Duration) bool,
	do func(ctx context.Context, w *bench.Writer) (rows int, how bench.Outcome, commit time.Duration)) phaseLoad {
	var (
		mu   sync.Mutex
		load phaseLoad
	)
	pctx, stop := context.WithCancel(ctx)
	defer stop()
	begun := time.Now()
	go func() {
		for pctx.Err() == nil {
			if enough(time.Since(begun)) {
				stop()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	bench.Paced(pctx, ws, rate, func(wr *bench.Writer) {
		rows, how, commit := do(ctx, wr) // ctx, not pctx: see above
		mu.Lock()
		defer mu.Unlock()
		switch how {
		case bench.Committed:
			load.txns++
			load.changes += rows
			load.commits = append(load.commits, commit)
		case bench.Unsure:
			load.unsure++
		default:
			if ctx.Err() == nil {
				load.refused++
			}
		}
	})
	return load
}

// get fetches a page and reads all of it, and says how long that took.
func get(ctx context.Context, url string) (time.Duration, int64, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return 0, 0, err
	}
	begun := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	took := time.Since(begun)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s: %s", url, resp.Status)
	}
	return took, n, err
}

func (res *MeasureResult) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Measurements\n\n")
	fmt.Fprintf(&b, "Made by `docker compose -f compose.bench.yaml run --rm measure` on %s.\n\n", res.When)
	fmt.Fprintf(&b, "Machine: %s. The writers, the recorder and Postgres all share it.\n\n", res.Machine.line())
	fmt.Fprintf(&b, "%d connections wrote town life: mostly one row at a time (moods, roofs, trees), sometimes a whole street\n", res.Writers)
	b.WriteString("or the whole town, now and then a wood of 200 trees. Each transaction is signed, as the townsfolk's are.\n\n")

	b.WriteString("## Changes per second and commit-to-capture delay\n\n")
	b.WriteString("Delay is from the commit time that Postgres gives a transaction until the transaction is on the recorder's disk,\n")
	b.WriteString("synced, and readable from the history. For comparison, the last column is how long Postgres itself took to answer\n")
	b.WriteString("COMMIT. Postgres only sends a transaction down the change feed once its own log is safely on disk, so a slow flush\n")
	b.WriteString("of its log shows up in both.\n\n")
	b.WriteString("| Writing | Transactions/s | Changes/s | Delay p50 | Delay p99 | Delay max | COMMIT p99 |\n| --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, p := range res.Phases {
		fmt.Fprintf(&b, "| %s | %.0f | %.0f | %s | %s | %s | %s |\n", p.Name, p.TxnsPerSec, p.ChangesPerSec,
			bench.Millis(p.Delay.P50), bench.Millis(p.Delay.P99), bench.Millis(p.Delay.Max), bench.Millis(p.Commit.P99))
	}
	if n := len(res.Phases); n > 0 {
		p := res.Phases[n-1]
		fmt.Fprintf(&b, "\nThe last row is the most that was written and recorded: %d transactions with %d changes in %.1f seconds,\n", p.Txns, p.Changes, p.Seconds)
		b.WriteString("counted until the last of them was on disk.")
		if p.Delay.Max < 500*time.Millisecond {
			b.WriteString(" The recorder kept up all the while (see its delay), so the limit here was\nthe writers and Postgres on this machine, not the recorder. Its own limit is higher, and wasn't reached.")
		}
		b.WriteString("\n")
	}

	b.WriteString("\n## Rewinding\n\n")
	fmt.Fprintf(&b, "%d past moments, picked at random over the whole history, each asked for as the page does (`GET /api/state?at=`)\n", res.Rewind.N)
	fmt.Fprintf(&b, "and timed until the whole answer (%s on average) had arrived. Each one is the nearest snapshot plus the changes since.\n\n", bench.Size(res.RewindBytes))
	b.WriteString("| | p50 | p99 (the slowest 1%) | max |\n| --- | ---: | ---: | ---: |\n")
	fmt.Fprintf(&b, "| Rewind | %s | %s | %s |\n", bench.Millis(res.Rewind.P50), bench.Millis(res.Rewind.P99), bench.Millis(res.Rewind.Max))
	fmt.Fprintf(&b, "| Story of one person (`GET /api/row`, newest 60 of about %d changes) | %s | %s | %s |\n", res.RowChanges,
		bench.Millis(res.RowStory.P50), bench.Millis(res.RowStory.P99), bench.Millis(res.RowStory.Max))

	b.WriteString("\n## Disk\n\n")
	b.WriteString("| | |\n| --- | ---: |\n")
	fmt.Fprintf(&b, "| Changes recorded | %d in %d records |\n", res.Changes, res.Records)
	fmt.Fprintf(&b, "| Segment files | %s |\n", bench.Size(res.LogBytes))
	fmt.Fprintf(&b, "| Snapshots | %s in %d files (the town has %d rows) |\n", bench.Size(res.SnapBytes), res.Snapshots, res.TownRows)
	fmt.Fprintf(&b, "| **Disk per million changes** | **%s** (%s of it segments) |\n", bench.Size(int64(res.PerMillion)), bench.Size(int64(res.LogPerMillion)))
	fmt.Fprintf(&b, "| Opening the whole history (every checksum is checked) | %s |\n", bench.Millis(res.Open))
	fmt.Fprintf(&b, "| Memory it holds once open | %s |\n", bench.Size(res.OpenHeap))
	return b.String()
}
