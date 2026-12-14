package demo

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakes stands in for real programs, and writes down what happens to them.
type fakes struct {
	mu     sync.Mutex
	events []string
	live   map[string]*fake
	pids   int
}

type fake struct {
	name string
	f    *fakes
	once sync.Once
	done chan struct{}
	pid  int
	// ignore makes it deaf to the polite signal, so only os.Kill ends it.
	ignore bool
}

func (p *fake) Signal(sig os.Signal) error {
	p.f.note(p.name + " got " + sig.String())
	if sig == os.Kill || !p.ignore {
		p.exit()
	}
	return nil
}

func (p *fake) Done() <-chan struct{} { return p.done }

func (p *fake) Pid() int { return p.pid }

func (p *fake) exit() {
	p.once.Do(func() {
		p.f.note(p.name + " ended")
		close(p.done)
	})
}

func (f *fakes) note(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, s)
}

func (f *fakes) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

func (f *fakes) child(name string, ready func(context.Context, int) error) Child {
	return Child{Name: name, Stop: os.Interrupt, Ready: ready, Start: func() (Process, error) {
		f.note(name + " started")
		p := &fake{name: name, f: f, done: make(chan struct{})}
		f.mu.Lock()
		if f.live == nil {
			f.live = map[string]*fake{}
		}
		f.pids++
		p.pid = 100 + f.pids
		f.live[name] = p
		f.mu.Unlock()
		return p, nil
	}}
}

func (f *fakes) proc(name string) *fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[name]
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited in vain for %s", what)
}

// health remembers what the supervisor last said about the town.
type health struct {
	ok  atomic.Bool
	why atomic.Value
}

func (h *health) set(ok bool, why string) { h.ok.Store(ok); h.why.Store(why) }

func TestChildrenStartInOrderOnceTheOneBeforeIsReady(t *testing.T) {
	f := &fakes{}
	var dbUp atomic.Bool
	db := f.child("db", func(context.Context, int) error {
		if !dbUp.Load() {
			return errors.New("not yet")
		}
		return nil
	})
	h := &health{}
	s := &Supervisor{Children: []Child{db, f.child("recorder", nil), f.child("townsfolk", nil)},
		Log: quiet(), Health: h.set, Every: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()

	time.Sleep(30 * time.Millisecond)
	if got := f.seen(); !slices.Equal(got, []string{"db started"}) {
		t.Fatalf("while the database wasn't ready: %v", got)
	}
	if h.ok.Load() {
		t.Fatal("healthy before the database was ready")
	}
	dbUp.Store(true)
	waitFor(t, "a healthy town", h.ok.Load)
	if got := f.seen(); !slices.Equal(got, []string{"db started", "recorder started", "townsfolk started"}) {
		t.Fatalf("start order: %v", got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAChildThatEndsIsStartedAgain(t *testing.T) {
	f := &fakes{}
	h := &health{}
	s := &Supervisor{Children: []Child{f.child("db", nil), f.child("recorder", nil)},
		Log: quiet(), Health: h.set, Every: time.Millisecond, Backoff: func(int) time.Duration { return 50 * time.Millisecond }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "a healthy town", h.ok.Load)

	first := f.proc("recorder")
	first.exit() // it crashed
	waitFor(t, "the health check to notice", func() bool { return !h.ok.Load() })
	if why, _ := h.why.Load().(string); why == "" {
		t.Error("an unhealthy town should say why")
	}
	waitFor(t, "a second recorder", func() bool { return f.proc("recorder") != first })
	waitFor(t, "a healthy town again", h.ok.Load)
	n := 0
	for _, e := range f.seen() {
		if e == "db started" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the database was started %d times; only the recorder ended", n)
	}
}

// Ready must hear the pid of the run it is asked about, so PostgresReady can
// tell a pid file of this run from one an earlier run left behind.
func TestReadyHearsThePidOfTheCurrentRun(t *testing.T) {
	f := &fakes{}
	var asked atomic.Int64
	db := f.child("db", func(_ context.Context, pid int) error {
		asked.Store(int64(pid))
		return nil
	})
	h := &health{}
	s := &Supervisor{Children: []Child{db}, Log: quiet(), Health: h.set, Every: time.Millisecond,
		Backoff: func(int) time.Duration { return time.Millisecond }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "a healthy town", h.ok.Load)
	first := f.proc("db")
	waitFor(t, "the first run's pid", func() bool { return asked.Load() == int64(first.Pid()) })
	first.exit()
	waitFor(t, "a second db", func() bool { return f.proc("db") != first })
	second := f.proc("db")
	if second.Pid() == first.Pid() {
		t.Fatal("the fakes should have different pids")
	}
	waitFor(t, "the second run's pid", func() bool { return asked.Load() == int64(second.Pid()) })
}

func TestStoppingGoesInReverseOrderAndWaits(t *testing.T) {
	f := &fakes{}
	h := &health{}
	s := &Supervisor{Children: []Child{f.child("db", nil), f.child("recorder", nil), f.child("townsfolk", nil)},
		Log: quiet(), Health: h.set, Every: time.Millisecond, Grace: 100 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	waitFor(t, "a healthy town", h.ok.Load)
	f.proc("recorder").ignore = true // it hangs, so it must be killed after the grace time

	start := len(f.seen())
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the supervisor didn't finish stopping")
	}
	want := []string{
		"townsfolk got interrupt", "townsfolk ended",
		"recorder got interrupt", "recorder got killed", "recorder ended",
		"db got interrupt", "db ended",
	}
	if got := f.seen()[start:]; !slices.Equal(got, want) {
		t.Fatalf("stopping:\n got %v\nwant %v", got, want)
	}
	if h.ok.Load() {
		t.Error("still healthy after stopping")
	}
}

func TestBackoffGrowsAndHasALimit(t *testing.T) {
	prev := time.Duration(0)
	for n := range 20 {
		d := Backoff(n)
		if d < prev {
			t.Fatalf("attempt %d waits %v, less than the one before (%v)", n, d, prev)
		}
		if d > 10*time.Second {
			t.Fatalf("attempt %d waits %v, more than 10s", n, d)
		}
		prev = d
	}
	if Backoff(0) > time.Second {
		t.Errorf("the first restart should be quick, not %v", Backoff(0))
	}
}
