package demo

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"
)

// Process is a running child program.
type Process interface {
	Signal(os.Signal) error
	// Pid is its process id.
	Pid() int
	// Done is closed once the program has ended.
	Done() <-chan struct{}
}

// Child is one program the supervisor keeps running.
type Child struct {
	Name  string
	Start func() (Process, error)
	// Stop is the polite way to ask it to end. After the grace time it gets os.Kill.
	Stop os.Signal
	// Ready, if set, answers nil once the program can do its job. The next child
	// is only started after that, and the town is only healthy while it holds.
	// It is asked again every second, so it should be cheap. pid is the process
	// id of the run being asked about, so a sign left by an earlier run (such
	// as a stale pid file) can be told apart from one of this run.
	Ready func(ctx context.Context, pid int) error
}

// Supervisor starts its children in order, each once the one before is ready,
// starts again any that ends, and stops them in reverse order. It is small on
// purpose: three programs, no configuration file.
type Supervisor struct {
	Children []Child
	Log      *slog.Logger
	// Health hears whether the whole town is live, and if not, why not.
	Health func(ok bool, why string)
	// Every is how often to look once a child is ready (default 1s); before that
	// it is looked at every Quick (default 50ms, or Every if that is shorter),
	// so a cold start doesn't lose a second at each step. Grace is how long a
	// child may take to stop (default 10s), and Backoff how long to wait before
	// starting a child again after its n-th end in a row (default Backoff).
	Every   time.Duration
	Quick   time.Duration
	Grace   time.Duration
	Backoff func(n int) time.Duration
}

// Backoff is a short wait at first, then longer ones, never more than 10s.
func Backoff(n int) time.Duration {
	d := 250 * time.Millisecond
	for range n {
		d *= 2
		if d >= 10*time.Second {
			return 10 * time.Second
		}
	}
	return d
}

// keeper looks after one child.
type keeper struct {
	Child
	mu      sync.Mutex
	proc    Process // nil while it isn't running
	ready   bool    // Ready answered nil since this run began
	stopped chan struct{}
}

func (k *keeper) running() (Process, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.proc, k.ready
}

// Run supervises until ctx ends, then stops everything and returns.
func (s *Supervisor) Run(ctx context.Context) error {
	if s.Every == 0 {
		s.Every = time.Second
	}
	if s.Quick == 0 {
		s.Quick = min(s.Every, 50*time.Millisecond)
	}
	if s.Grace == 0 {
		s.Grace = 10 * time.Second
	}
	if s.Backoff == nil {
		s.Backoff = Backoff
	}
	health := s.Health
	if health == nil {
		health = func(bool, string) {}
	}
	health(false, "starting")

	// Each keeper has its own context, so they can be stopped one by one.
	keepers := make([]*keeper, len(s.Children))
	cancels := make([]context.CancelFunc, len(s.Children))
	defer func() {
		health(false, "stopping")
		for i := len(keepers) - 1; i >= 0; i-- {
			if keepers[i] == nil {
				continue
			}
			cancels[i]()
			<-keepers[i].stopped
		}
	}()
	for i, c := range s.Children {
		k := &keeper{Child: c, stopped: make(chan struct{})}
		kctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		keepers[i], cancels[i] = k, cancel
		go s.keep(kctx, k)
		// The next one waits until this one is ready, so the recorder doesn't
		// begin with a minute of "can't reach the database".
		for {
			if _, ok := k.running(); ok {
				break
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(s.Quick):
			}
		}
	}

	tick := time.NewTicker(s.Every)
	defer tick.Stop()
	for {
		ok, why := true, ""
		for _, k := range keepers {
			p, ready := k.running()
			switch {
			case p == nil:
				ok, why = false, k.Name+" isn't running"
			case !ready:
				ok, why = false, k.Name+" isn't ready"
			}
			if !ok {
				break
			}
		}
		health(ok, why)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// keep runs one child over and over until ctx ends, then stops it.
func (s *Supervisor) keep(ctx context.Context, k *keeper) {
	defer close(k.stopped)
	failures := 0
	for ctx.Err() == nil {
		began := time.Now()
		p, err := k.Start()
		if err != nil {
			s.Log.Error("couldn't start", "program", k.Name, "reason", err)
		} else {
			s.Log.Info("started", "program", k.Name)
			k.mu.Lock()
			k.proc, k.ready = p, k.Ready == nil
			k.mu.Unlock()
			s.watch(ctx, k, p)
			k.mu.Lock()
			k.proc, k.ready = nil, false
			k.mu.Unlock()
		}
		if ctx.Err() != nil {
			return
		}
		// A program that ran for a good while before ending gets a quick
		// restart; one that keeps falling over waits longer each time.
		if time.Since(began) > time.Minute {
			failures = 0
		}
		wait := s.Backoff(failures)
		failures++
		s.Log.Warn("ended, will start it again", "program", k.Name, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// watch waits for p to end, asking it whether it is ready meanwhile. When ctx
// ends it asks p to stop, and kills it after the grace time.
func (s *Supervisor) watch(ctx context.Context, k *keeper, p Process) {
	for {
		if k.Ready != nil {
			cctx, cancel := context.WithTimeout(ctx, max(s.Every, time.Second))
			err := k.Ready(cctx, p.Pid())
			cancel()
			k.mu.Lock()
			was := k.ready
			k.ready = err == nil
			k.mu.Unlock()
			if err == nil && !was {
				s.Log.Info("ready", "program", k.Name)
			}
		}
		next := s.Every
		if _, ready := k.running(); !ready {
			next = s.Quick
		}
		select {
		case <-p.Done():
			return
		case <-ctx.Done():
			s.Log.Info("stopping", "program", k.Name)
			p.Signal(k.Stop)
			select {
			case <-p.Done():
			case <-time.After(s.Grace):
				s.Log.Warn("didn't stop in time, killing it", "program", k.Name)
				p.Signal(os.Kill)
				<-p.Done()
			}
			return
		case <-time.After(next):
		}
	}
}
