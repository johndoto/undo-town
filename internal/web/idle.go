package web

import (
	"context"
	"time"

	"undo-town/internal/town"
)

// Asleep when nobody watches. In the public demo the townsfolk doze off once no
// page has had a live stream open for a while (Public.IdlePause, a minute), and
// wake up as soon as somebody opens one. A small container then does almost
// nothing while nobody looks, and the history doesn't fill up with a town
// living its life for nobody.
//
// Dozing is the pause button's switch (see town.Doze), marked as a pause nobody
// chose: so the timeline shows it like any pause, and a pause somebody did
// choose is left alone. A dozing page (awake.js) has no stream, so it counts
// as nobody.

// sleeper is what dozing needs of the townsfolk. Server.sleep is one, so tests
// can pretend.
type sleeper interface {
	now(ctx context.Context) (jsonTownsfolk, bool) // ok is false if nobody can tell
	doze(ctx context.Context) error
	wake(ctx context.Context) error
}

// idler decides when the townsfolk doze off and when they wake.
type idler struct {
	after      time.Duration
	aloneSince time.Time // zero while somebody watches
}

// next says what to do now ("doze", "wake" or ""), with watching pages open
// and the townsfolk as they are.
func (i *idler) next(now time.Time, watching int64, folk jsonTownsfolk) string {
	if watching > 0 {
		i.aloneSince = time.Time{}
		if folk.Asleep {
			return "wake"
		}
		return ""
	}
	if i.aloneSince.IsZero() {
		i.aloneSince = now
	}
	if !folk.Paused && now.Sub(i.aloneSince) >= i.after {
		return "doze"
	}
	return ""
}

// WatchForVisitors lets the townsfolk doze off and wake up, until ctx ends.
// It does nothing unless public mode has an IdlePause.
func (s *Server) WatchForVisitors(ctx context.Context) {
	if !s.public.On || s.public.IdlePause <= 0 {
		return
	}
	i := idler{after: s.public.IdlePause}
	tick := time.NewTicker(s.idleLook)
	defer tick.Stop()
	for {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if folk, ok := s.sleep.now(lctx); ok {
			var err error
			switch i.next(time.Now(), s.watching.Load(), folk) {
			case "doze":
				if err = s.sleep.doze(lctx); err == nil {
					s.log.Info("the townsfolk dozed off: nobody is watching", "for", s.public.IdlePause)
				}
			case "wake":
				if err = s.sleep.wake(lctx); err == nil {
					s.log.Info("the townsfolk woke up: somebody is watching")
				}
			}
			if err != nil {
				s.log.Warn("couldn't let the townsfolk doze or wake", "reason", err)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// rouse wakes dozing townsfolk for a page that has just opened a stream, before
// it hears anything, so it doesn't first see them asleep.
func (s *Server) rouse(ctx context.Context) {
	if !s.public.On || s.public.IdlePause <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if folk, ok := s.sleep.now(ctx); ok && folk.Asleep {
		if err := s.sleep.wake(ctx); err != nil {
			s.log.Warn("couldn't wake the townsfolk", "reason", err)
			return
		}
		s.log.Info("the townsfolk woke up: somebody is watching")
	}
}

// The real townsfolk, through the switch in the database.

func (f *townsfolk) now(ctx context.Context) (jsonTownsfolk, bool) {
	list, ok := f.stretches(ctx, time.Second, true)
	return describeTownsfolk(list), ok
}

func (f *townsfolk) doze(ctx context.Context) error { return f.switched(ctx, town.Doze) }
func (f *townsfolk) wake(ctx context.Context) error { return f.switched(ctx, town.Wake) }

// switched flips the switch with do, and reads it again straight after, so
// the numbers the pages get every second say so at once.
func (f *townsfolk) switched(ctx context.Context, do func(context.Context, town.Beginner) error) error {
	pool, err := f.pool()
	if err != nil {
		return err
	}
	if err := do(ctx, pool); err != nil {
		return err
	}
	f.mu.Lock()
	f.tried, f.read = time.Time{}, time.Time{}
	f.mu.Unlock()
	f.stretches(ctx, 0, true)
	return nil
}
