package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/bench"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
)

// CrashResult is what one crash run found.
type CrashResult struct {
	When    string  `json:"when"`
	Machine Machine `json:"machine"`
	Seconds float64 `json:"seconds"`
	Writers int     `json:"writers"`

	Kills         int     `json:"kills"`          // SIGKILLs sent to the recorder
	KillsStarting int     `json:"kills_starting"` // of those, while it was still starting up
	Tears         int     `json:"tears"`          // kills after which the test also left half a record at the end
	Torn          int     `json:"torn"`           // starts that found a half-written record and cut it off
	TornBytes     int64   `json:"torn_bytes"`
	Ahead         int     `json:"ahead"`          // starts with transactions on disk that Postgres hadn't heard were safe
	WriterTxns    int64   `json:"writer_txns"`    // transactions the writers committed
	WriterChanges int64   `json:"writer_changes"` // rows they changed
	TxnsPerSecond float64 `json:"txns_per_second"`
	Failed        int64   `json:"failed"` // transactions Postgres refused, such as deadlocks: not committed, so not expected

	Verdict    bench.Verdict `json:"verdict"`
	TablesSame bool          `json:"tables_same"` // the history's last moment is the same as the real tables
	Mismatch   string        `json:"mismatch,omitempty"`
	Pass       bool          `json:"pass"`
}

func crash(ctx context.Context, log *slog.Logger, args []string) error {
	f := flag.NewFlagSet("crash", flag.ExitOnError)
	bin := f.String("recorder", "undo-town", "the undo-town program to start and kill")
	dur := f.Duration("for", 2*time.Minute, "how long to keep killing it")
	writers := f.Int("writers", 8, "connections writing at full speed")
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
	dir, clean, err := newRun("crash-")
	if err != nil {
		return err
	}
	res := CrashResult{When: stamp(), Machine: machine(ctx, url), Writers: *writers}

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	ws, err := bench.Writers(ctx, pool, *writers)
	if err != nil {
		return err
	}
	ledger := bench.NewLedger()
	var committed, changes, failed atomic.Int64
	var firstErr sync.Once
	write := func(ctx context.Context, w *bench.Writer, label string) bench.Outcome {
		rows, how, err := w.Do(ctx, label)
		switch how {
		case bench.Committed:
			ledger.Committed(label, rows)
			committed.Add(1)
			changes.Add(int64(rows))
		case bench.Unsure:
			ledger.Unsure(label, rows)
		case bench.RolledBack:
			if err != nil && ctx.Err() == nil {
				failed.Add(1)
				firstErr.Do(func() { log.Info("a transaction was refused; that happens and isn't counted", "reason", err) })
			}
		}
		return how
	}

	// The recorder has to be there once before the writers begin: it makes the
	// slot, and only changes after that can be in the history.
	c, err := startRecorder(*bin, url, dir)
	if err != nil {
		return err
	}
	if err := c.waitReady(ctx, 2*time.Minute); err != nil {
		return err
	}

	wctx, stopWriters := context.WithCancel(ctx)
	writing := make(chan struct{})
	began := time.Now()
	go func() {
		defer close(writing)
		count := make([]int, len(ws))
		bench.Paced(wctx, ws, 0, func(w *bench.Writer) {
			write(wctx, w, fmt.Sprintf("crash %d/%d", w.N(), count[w.N()]))
			count[w.N()]++
		})
	}()

	log.Info("killing the recorder again and again", "for", *dur, "writers", *writers)
	startup := time.Second // how long a start takes, as last seen
	deadline := time.Now().Add(*dur)
	for kill := 0; time.Now().Before(deadline) && ctx.Err() == nil; kill++ {
		if kill > 0 {
			// Let the writers get ahead while it is down.
			time.Sleep(time.Duration(rand.IntN(400)) * time.Millisecond)
			confirmed := slotConfirmed(ctx, pool)
			if c, err = startRecorder(*bin, url, dir); err != nil {
				stopWriters()
				<-writing
				return err
			}
			c.confirmed = confirmed
		}
		started := time.Now()
		if kill%6 == 5 {
			// Now and then, while it opens the files or catches up.
			time.Sleep(time.Duration(rand.Int64N(int64(startup))))
			select {
			case <-c.ready:
			default:
				res.KillsStarting++
			}
		} else {
			if err := c.waitReady(ctx, 2*time.Minute); err != nil {
				stopWriters()
				<-writing
				return err
			}
			startup = time.Since(started)
			time.Sleep(time.Duration(20+rand.IntN(1500)) * time.Millisecond)
		}
		c.kill()
		res.Kills++
		res.note(c)
		// A SIGKILL seldom lands inside a write, so every third time the test
		// does what that would leave: the first part of a record at the end.
		select {
		case <-c.ready:
			if kill%3 == 1 {
				torn, err := tear(dir)
				if err != nil {
					stopWriters()
					<-writing
					return err
				}
				if torn {
					res.Tears++
				}
			}
		default:
		}
		if res.Kills%10 == 0 {
			log.Info("still killing", "kills", res.Kills, "committed", committed.Load(), "torn", res.Torn, "ahead", res.Ahead)
		}
	}
	stopWriters()
	<-writing
	res.Seconds = time.Since(began).Seconds()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	// Once more, and this time let it finish. A last transaction marks the end:
	// when it is in the files, everything before it is too.
	log.Info("the writers have stopped; letting the recorder catch up", "kills", res.Kills)
	confirmed := slotConfirmed(ctx, pool)
	if c, err = startRecorder(*bin, url, dir); err != nil {
		return err
	}
	c.confirmed = confirmed
	if err := c.waitReady(ctx, 2*time.Minute); err != nil {
		return err
	}
	for write(ctx, ws[0], "crash final") != bench.Committed {
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if err := waitForLabel(ctx, dir, "crash final", 3*time.Minute); err != nil {
		c.kill()
		return err
	}
	if err := c.stop(); err != nil {
		return err
	}
	res.note(c)
	res.WriterTxns, res.WriterChanges, res.Failed = committed.Load(), changes.Load(), failed.Load()
	res.TxnsPerSecond = float64(res.WriterTxns) / res.Seconds

	log.Info("checking every record against what the writers committed")
	store, err := history.Open(dir, history.Options{})
	if err != nil {
		return fmt.Errorf("opening what the recorder left: %w", err)
	}
	check := bench.NewCheck(ledger)
	if err := store.Range(1, store.Last(), func(r *history.Record) error { check.See(r); return nil }); err != nil {
		store.Close()
		return err
	}
	res.Verdict = check.Verdict()
	if err := store.Mismatch(); err != nil {
		res.Mismatch = err.Error()
	}
	real, err := recorder.CopyNow(ctx, url)
	if err != nil {
		store.Close()
		return err
	}
	res.TablesSame = true
	store.View(func(st *history.State) {
		for name, want := range real.Tables {
			got := st.Tables[name]
			if got == nil || !reflect.DeepEqual(got.Rows, want.Rows) {
				res.TablesSame = false
				log.Error("a table differs from the history", "table", name)
			}
		}
	})
	store.Close()

	res.Pass = res.Verdict.OK() && res.TablesSame && res.Torn >= res.Tears && res.Mismatch == "" && res.Kills >= 5 && res.Verdict.Expected > 1000
	if err := save(*out, "crash", res, res.markdown()); err != nil {
		return err
	}
	fmt.Print(res.markdown())
	if !res.Pass {
		return fmt.Errorf("the history isn't what was committed; the files are kept in %s", dir)
	}
	clean()
	return nil
}

func (res *CrashResult) note(c *recorderProcess) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cut > 0 {
		res.Torn++
		res.TornBytes += c.cut
	}
	if c.from != 0 && c.confirmed != 0 && c.from > c.confirmed {
		res.Ahead++
	}
}

// tear appends the first part of the newest file's last record to its end, which
// is what a crash in the middle of writing the next record would leave behind. The
// recorder must notice, cut it off, and have the transaction sent again.
func tear(dir string) (bool, error) {
	logs, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil || len(logs) == 0 {
		return false, err
	}
	slices.Sort(logs)
	newest := logs[len(logs)-1]
	b, err := os.ReadFile(newest)
	if err != nil {
		return false, err
	}
	// Walk the frames (8-byte header: length, checksum) to find the last one.
	last, end := -1, 8
	for end+8 <= len(b) {
		n := int(binary.LittleEndian.Uint32(b[end:]))
		if end+8+n > len(b) {
			break
		}
		last, end = end, end+8+n
	}
	if last < 0 || end-last < 2 {
		return false, nil // nothing in it yet
	}
	frame := b[last:end]
	f, err := os.OpenFile(newest, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return false, err
	}
	if _, err := f.Write(frame[:1+rand.IntN(len(frame)-1)]); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}

// slotConfirmed is how far Postgres has been told that our files go.
func slotConfirmed(ctx context.Context, pool *pgxpool.Pool) pglogrepl.LSN {
	var s string
	err := pool.QueryRow(ctx, `SELECT coalesce(confirmed_flush_lsn, '0/0')::text FROM pg_replication_slots WHERE slot_name = $1`, recorder.Slot).Scan(&s)
	if err != nil {
		return 0
	}
	lsn, _ := pglogrepl.ParseLSN(s)
	return lsn
}

// waitForLabel waits until a transaction with this label is in the files. It reads
// them the way a second program would, while the recorder keeps writing.
func waitForLabel(ctx context.Context, dir, label string, limit time.Duration) error {
	end := time.Now().Add(limit)
	for {
		if store, err := history.Open(dir, history.Options{ReadOnly: true}); err == nil {
			recs, _ := store.List(0, 100, 0)
			store.Close()
			for _, r := range recs {
				if r.Label == label {
					return nil
				}
			}
		}
		if time.Now().After(end) {
			return fmt.Errorf("%q didn't reach the history within %v", label, limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// recorderProcess is one run of "undo-town record", watched through its log.
type recorderProcess struct {
	cmd    *exec.Cmd
	ready  chan struct{} // closed when it says it is recording
	exited chan struct{}

	mu        sync.Mutex
	from      pglogrepl.LSN // where it asked the feed to start: the end of its files
	confirmed pglogrepl.LSN // what Postgres had been told before it started
	cut       int64         // bytes of a torn record it cut off
	tail      []string      // its last lines, for when something goes wrong
}

func startRecorder(bin, url, dir string) (*recorderProcess, error) {
	cmd := exec.Command(bin, "record")
	cmd.Env = append(os.Environ(), "DATABASE_URL="+url, "HISTORY_DIR="+dir, "ADDR=127.0.0.1:18090")
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &recorderProcess{cmd: cmd, ready: make(chan struct{}), exited: make(chan struct{})}
	go func() {
		ready := sync.OnceFunc(func() { close(p.ready) })
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			p.heard(sc.Text(), ready)
		}
		cmd.Wait() // only after reading everything, as os/exec asks
		close(p.exited)
	}()
	return p, nil
}

// heard takes one line of the recorder's log (log/slog's text format).
func (p *recorderProcess) heard(line string, ready func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tail = append(p.tail, line)
	if len(p.tail) > 30 {
		p.tail = p.tail[1:]
	}
	switch {
	case strings.Contains(line, " msg=recording "):
		if lsn, err := pglogrepl.ParseLSN(field(line, "from")); err == nil {
			p.from = lsn
		}
		ready()
	case strings.Contains(line, "half-written record"):
		p.cut, _ = strconv.ParseInt(field(line, "bytes"), 10, 64)
	}
}

// field finds name=value in a log line.
func field(line, name string) string {
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, name+"="); ok {
			return v
		}
	}
	return ""
}

func (p *recorderProcess) waitReady(ctx context.Context, limit time.Duration) error {
	select {
	case <-p.ready:
		return nil
	case <-p.exited:
		return fmt.Errorf("the recorder stopped by itself:\n%s", p.lastLines())
	case <-time.After(limit):
		p.kill()
		return fmt.Errorf("the recorder didn't start recording within %v:\n%s", limit, p.lastLines())
	case <-ctx.Done():
		p.kill()
		return ctx.Err()
	}
}

// kill is a SIGKILL: no warning, no flushing, no closing of files.
func (p *recorderProcess) kill() {
	p.cmd.Process.Kill()
	<-p.exited
}

// stop asks it to finish politely, as docker compose stop would.
func (p *recorderProcess) stop() error {
	p.cmd.Process.Signal(os.Interrupt)
	select {
	case <-p.exited:
		return nil
	case <-time.After(30 * time.Second):
		p.kill()
		return errors.New("the recorder didn't stop when asked")
	}
}

func (p *recorderProcess) lastLines() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.tail, "\n")
}

func (res *CrashResult) markdown() string {
	v := res.Verdict
	var b strings.Builder
	verdict := "PASSED"
	if !res.Pass {
		verdict = "FAILED"
	}
	fmt.Fprintf(&b, "# Crash test: %s\n\n", verdict)
	fmt.Fprintf(&b, "Made by `docker compose -f compose.bench.yaml run --rm crash` on %s.\n\n", res.When)
	fmt.Fprintf(&b, "Machine: %s.\n\n", res.Machine.line())
	fmt.Fprintf(&b, "For %.0f seconds, %d connections wrote to the town as fast as they could, and the recorder was killed\n", res.Seconds, res.Writers)
	b.WriteString("with SIGKILL at random moments: no warning, no flushing, no closing of files. Each time it was started again.\n")
	b.WriteString("Every transaction carried a label of its own, so each one could be looked for in the history afterwards.\n\n")
	row := func(what string, n any) { fmt.Fprintf(&b, "| %s | %v |\n", what, n) }
	b.WriteString("| | |\n| --- | ---: |\n")
	row("Kills", res.Kills)
	row("of which while it was still starting up", res.KillsStarting)
	row("Kills after which the test also left the first part of a record at the end of the newest file", res.Tears)
	row("Starts that found a half-written record and cut it off", res.Torn)
	row("Starts where the files held transactions that Postgres hadn't yet been told were safe (they must not be stored twice)", res.Ahead)
	row("Transactions committed by the writers", res.WriterTxns)
	row("Rows they changed", res.WriterChanges)
	row("Transactions per second, on average", fmt.Sprintf("%.0f", res.TxnsPerSecond))
	row("Transactions Postgres refused (deadlocks and the like: never committed, so not expected)", res.Failed)
	b.WriteString("\n**What the history holds**\n\n")
	b.WriteString("| | |\n| --- | ---: |\n")
	row("Committed transactions found", fmt.Sprintf("%d of %d", v.Found, v.Expected))
	row("Lost: committed, but not in the history", len(v.Lost))
	row("Doubled: in the history more than once", len(v.Doubled))
	row("With a different number of rows than were changed", len(v.Short))
	row("With a label nobody committed", len(v.Strange))
	row("Out of log order", v.OutOfOrder)
	row("Gaps reported", len(v.Gaps))
	row("COMMITs that got no answer (may be there once, never twice)", fmt.Sprintf("%d, %d found", v.Unsure, v.UnsureFound))
	same := "yes"
	if !res.TablesSame {
		same = "**no**"
	}
	row("Last moment in the history is the same as the real tables, value for value", same)
	if res.Mismatch != "" {
		row("A change that didn't fit", res.Mismatch)
	}
	show := func(name string, l []string) {
		if len(l) > 0 {
			fmt.Fprintf(&b, "\n%s: %s", name, strings.Join(l[:min(len(l), 10)], ", "))
			if len(l) > 10 {
				fmt.Fprintf(&b, " and %d more", len(l)-10)
			}
			b.WriteString("\n")
		}
	}
	show("Lost", v.Lost)
	show("Doubled", v.Doubled)
	show("Rows differ", v.Short)
	show("Unknown", v.Strange)
	show("Gaps", v.Gaps)
	return b.String()
}
