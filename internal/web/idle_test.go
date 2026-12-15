package web

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"
)

func TestIdlerDozesAfterAWhileAloneAndWakesForAVisitor(t *testing.T) {
	i := idler{after: time.Minute}
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	awake, asleep, chosen := jsonTownsfolk{}, jsonTownsfolk{Paused: true, Asleep: true}, jsonTownsfolk{Paused: true}
	steps := []struct {
		at       time.Duration
		watching int64
		now      jsonTownsfolk
		want     string
	}{
		{0, 1, awake, ""},                // somebody watches
		{10 * time.Second, 0, awake, ""}, // they left just now
		{69 * time.Second, 0, awake, ""}, // 59 seconds alone
		{70 * time.Second, 0, awake, "doze"},
		{71 * time.Second, 0, asleep, ""}, // asleep already: nothing more
		{80 * time.Second, 1, asleep, "wake"},
		{81 * time.Second, 1, awake, ""},
		{90 * time.Second, 0, awake, ""}, // alone again: a new minute begins
		{149 * time.Second, 0, awake, ""},
		{150 * time.Second, 0, chosen, ""}, // somebody pressed Pause: that stays
		{200 * time.Second, 1, chosen, ""}, // and isn't woken either
		{300 * time.Second, 0, chosen, ""},
	}
	for _, s := range steps {
		if got := i.next(t0.Add(s.at), s.watching, s.now); got != s.want {
			t.Errorf("at %v with %d watching and %+v: %q, want %q", s.at, s.watching, s.now, got, s.want)
		}
	}
}

// pretendFolk stands in for the townsfolk's switch in the database.
type pretendFolk struct {
	mu           sync.Mutex
	state        jsonTownsfolk
	dozes, wakes int
}

func (p *pretendFolk) now(context.Context) (jsonTownsfolk, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, true
}

func (p *pretendFolk) doze(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dozes++
	if !p.state.Paused {
		p.state = jsonTownsfolk{Paused: true, Asleep: true, Since: 1}
	}
	return nil
}

func (p *pretendFolk) wake(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wakes++
	if p.state.Asleep {
		p.state = jsonTownsfolk{}
	}
	return nil
}

func (p *pretendFolk) counts() (asleep bool, dozes, wakes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.Asleep, p.dozes, p.wakes
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

func TestTheTownsfolkDozeWhenNobodyWatchesAndWakeForAVisitor(t *testing.T) {
	p := PublicDefaults()
	p.IdlePause = 150 * time.Millisecond
	_, srv, s, _ := startTown(t, p)
	folk := &pretendFolk{}
	s.sleep, s.idleLook = folk, 5*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.WatchForVisitors(ctx)

	began := time.Now()
	until(t, "the townsfolk to doze off", func() bool { asleep, _, _ := folk.counts(); return asleep })
	if took := time.Since(began); took < p.IdlePause {
		t.Fatalf("dozed off after %v, before %v alone", took, p.IdlePause)
	}

	// Somebody opens the page: the townsfolk are awake before its first numbers come.
	stream, cancelStream := openStream(t, srv.URL)
	if asleep, _, wakes := folk.counts(); asleep || wakes == 0 {
		t.Fatalf("a page is open, and the townsfolk are still asleep (wakes %d)", wakes)
	}
	// While it is open, they stay awake, however long that is.
	time.Sleep(3 * p.IdlePause)
	if asleep, _, _ := folk.counts(); asleep {
		t.Fatal("dozed off while a page was open")
	}
	_, dozes, _ := folk.counts()
	if dozes != 1 {
		t.Fatalf("dozed %d times, want 1", dozes)
	}
	// It closes, and after a while alone they doze again.
	cancelStream()
	stream.Body.Close()
	until(t, "the townsfolk to doze off again", func() bool { asleep, _, _ := folk.counts(); return asleep })
}

func TestNobodyDozesLocally(t *testing.T) {
	_, srv, s, _ := startTown(t, Public{})
	folk := &pretendFolk{state: jsonTownsfolk{Paused: true, Asleep: true}}
	s.sleep, s.idleLook = folk, time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.WatchForVisitors(ctx)
	stream, cancelStream := openStream(t, srv.URL)
	defer cancelStream()
	defer stream.Body.Close()
	time.Sleep(50 * time.Millisecond)
	if _, dozes, wakes := folk.counts(); dozes+wakes != 0 {
		t.Fatalf("locally: %d dozes and %d wakes, want none", dozes, wakes)
	}
}

func TestIdlePauseFromEnv(t *testing.T) {
	for v, want := range map[string]time.Duration{"": time.Minute, "0": 0, "20s": 20 * time.Second} {
		p, err := PublicFromEnv(func(n string) string {
			return map[string]string{"PUBLIC_MODE": "1", "IDLE_PAUSE": v}[n]
		})
		if err != nil || p.IdlePause != want {
			t.Errorf("IDLE_PAUSE=%q: %v, %v; want %v", v, p.IdlePause, err, want)
		}
	}
	if _, err := PublicFromEnv(func(n string) string {
		return map[string]string{"PUBLIC_MODE": "1", "IDLE_PAUSE": "a while"}[n]
	}); err == nil {
		t.Error("IDLE_PAUSE=\"a while\" was taken")
	}
}

// openStream opens a live stream and waits for its first numbers.
func openStream(t *testing.T, base string) (*http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/events", nil)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("stream: %s", res.Status)
	}
	buf := make([]byte, 64)
	if _, err := res.Body.Read(buf); err != nil {
		cancel()
		t.Fatal(err)
	}
	return res, cancel
}
