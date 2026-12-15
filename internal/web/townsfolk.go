package web

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/town"
)

// The pause button. The switch itself is in the database (see town.Pause), so it
// holds for every page and survives restarts. Every open page wants to know about
// it every second, so this keeps a copy that is at most a moment old, read by one
// request at a time on a small pool of connections.
type townsfolk struct {
	pool func() (*pgxpool.Pool, error)

	mu    sync.Mutex
	known []town.Stretch // oldest first
	read  time.Time      // when known was read. Zero if it never was.
	tried time.Time      // when it was last asked for

	reading chan struct{} // one read at a time
}

func newTownsfolk(url string) *townsfolk {
	return &townsfolk{
		reading: make(chan struct{}, 1),
		pool: sync.OnceValues(func() (*pgxpool.Pool, error) {
			cfg, err := pgxpool.ParseConfig(url)
			if err != nil {
				return nil, err
			}
			cfg.MaxConns = 2
			cfg.ConnConfig.ConnectTimeout = 3 * time.Second
			cfg.ConnConfig.RuntimeParams["application_name"] = "undo-town pause button"
			return pgxpool.NewWithConfig(context.Background(), cfg) // connects when first used
		}),
	}
}

// how many pauses the page hears of. The timeline never shows more.
const pausesKept = 200

// stretches gives the pauses as they were known at most maxAge ago. If the copy is
// older, it is read again: right now if wait is set, otherwise in the background,
// and what is known so far is given meanwhile. ok is false if nothing is known.
func (f *townsfolk) stretches(ctx context.Context, maxAge time.Duration, wait bool) (list []town.Stretch, ok bool) {
	f.mu.Lock()
	stale := f.read.IsZero() || time.Since(f.read) > maxAge
	// After a failure, don't ask again at once, so a database that is away
	// doesn't hold up every second of every page.
	retry := time.Since(f.tried) > time.Second
	f.mu.Unlock()
	if stale && retry {
		if wait {
			f.refresh(ctx)
		} else {
			go f.refresh(context.Background())
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]town.Stretch(nil), f.known...), !f.read.IsZero()
}

// refresh reads the pauses again. It says whether it could.
func (f *townsfolk) refresh(ctx context.Context) bool {
	select {
	case f.reading <- struct{}{}:
		defer func() { <-f.reading }()
	case <-ctx.Done():
		return false
	}
	f.mu.Lock()
	f.tried = time.Now()
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pool, err := f.pool()
	if err != nil {
		return false
	}
	list, err := town.Pauses(ctx, pool, pausesKept)
	if err != nil {
		return false
	}
	f.mu.Lock()
	f.known, f.read = list, time.Now()
	f.mu.Unlock()
	return true
}

// reread reads the switch again straight after it was flipped. What was known
// before stays known meanwhile: forgetting it first would leave any page that
// asks during that moment with no answer at all (a 502).
func (f *townsfolk) reread(ctx context.Context) (jsonTownsfolk, bool) {
	if !f.refresh(ctx) {
		return jsonTownsfolk{}, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return describeTownsfolk(f.known), true
}

// flip pauses or resumes, and reads the switch again straight after.
func (f *townsfolk) flip(ctx context.Context, pause bool) (jsonTownsfolk, error) {
	pool, err := f.pool()
	if err != nil {
		return jsonTownsfolk{}, err
	}
	var began time.Time
	if pause {
		began, err = town.Pause(ctx, pool)
	} else {
		err = town.Resume(ctx, pool)
	}
	if err != nil {
		return jsonTownsfolk{}, err
	}
	if now, ok := f.reread(ctx); ok {
		return now, nil
	}
	if pause {
		return jsonTownsfolk{Paused: true, Since: began.UnixMilli()}, nil
	}
	return jsonTownsfolk{}, nil
}

type jsonTownsfolk struct {
	Paused bool  `json:"paused"`
	Since  int64 `json:"since,omitempty"`  // when the pause began, in milliseconds
	Asleep bool  `json:"asleep,omitempty"` // nobody chose it: they dozed off while nobody watched
}

func describeTownsfolk(list []town.Stretch) jsonTownsfolk {
	if n := len(list); n > 0 && list[n-1].To.IsZero() {
		return jsonTownsfolk{Paused: true, Since: list[n-1].From.UnixMilli(), Asleep: list[n-1].Asleep}
	}
	return jsonTownsfolk{}
}

// pausedStretches turns the pauses that reach into [from, ...] into pairs of
// milliseconds for the timeline. A pause that goes on has 0 as its end. A doze
// (nobody was watching) has a third number, 1.
func pausedStretches(list []town.Stretch, from time.Time) [][]int64 {
	out := [][]int64{}
	for _, s := range list {
		if !s.To.IsZero() && s.To.Before(from) {
			continue
		}
		var to int64
		if !s.To.IsZero() {
			to = s.To.UnixMilli()
		}
		p := []int64{s.From.UnixMilli(), to}
		if s.Asleep {
			p = append(p, 1)
		}
		out = append(out, p)
	}
	return out
}

// townsfolkState answers GET /api/townsfolk with whether they are paused, read
// from the database just now.
func (s *Server) townsfolkState(w http.ResponseWriter, r *http.Request) {
	list, ok := s.folk.stretches(r.Context(), 0, true)
	if !ok {
		http.Error(w, "The database can't be reached, so nobody knows what the townsfolk are doing.", http.StatusBadGateway)
		return
	}
	writeJSON(w, describeTownsfolk(list))
}

// pauseTownsfolk answers POST /api/townsfolk/pause and /api/townsfolk/resume. It
// returns once the switch is committed: from then on, nothing of theirs is.
func (s *Server) pauseTownsfolk(pause bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		now, err := s.folk.flip(ctx, pause)
		if err != nil {
			s.log.Error("flipping the townsfolk's switch", "pause", pause, "reason", err)
			http.Error(w, "The database didn't answer, so the townsfolk carry on as they were.", http.StatusBadGateway)
			return
		}
		s.log.Info("the townsfolk", "paused", now.Paused)
		writeJSON(w, now)
	}
}
