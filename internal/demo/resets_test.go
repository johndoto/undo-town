package demo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResetsFromEnv(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(name string) string {
			for i := 0; i < len(kv); i += 2 {
				if kv[i] == name {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	cases := []struct {
		name   string
		public bool
		get    func(string) string
		want   Resets
		bad    bool
	}{
		{"off when not public", false, env(), Resets{}, false},
		{"public defaults", true, env(), Resets{Every: 30 * time.Minute, MaxHistory: 64_000_000}, false},
		{"set by hand", true, env("RESET_EVERY", "5m", "RESET_HISTORY_MB", "8"), Resets{Every: 5 * time.Minute, MaxHistory: 8_000_000}, false},
		{"switched off", true, env("RESET_EVERY", "0", "RESET_HISTORY_MB", "0"), Resets{}, false},
		{"asked for without public mode", false, env("RESET_EVERY", "1h"), Resets{Every: time.Hour}, false},
		{"too often", true, env("RESET_EVERY", "1s"), Resets{}, true},
		{"not a time", true, env("RESET_EVERY", "half an hour"), Resets{}, true},
		{"not a size", true, env("RESET_HISTORY_MB", "lots"), Resets{}, true},
		{"negative size", true, env("RESET_HISTORY_MB", "-1"), Resets{}, true},
	}
	for _, c := range cases {
		got, err := ResetsFromEnv(c.get, c.public)
		if (err != nil) != c.bad {
			t.Errorf("%s: error %v", c.name, err)
			continue
		}
		if !c.bad && got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestResetIsDueAfterItsTimeOrPastTheSizeLimit(t *testing.T) {
	r := Resets{Every: 30 * time.Minute, MaxHistory: 1000}
	born := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if why := r.Due(born, born.Add(29*time.Minute), 999); why != "" {
		t.Errorf("young and small, yet due: %q", why)
	}
	if why := r.Due(born, born.Add(30*time.Minute), 10); !strings.Contains(why, "30m") {
		t.Errorf("after 30 minutes: %q", why)
	}
	if why := r.Due(born, born.Add(time.Minute), 1001); !strings.Contains(why, "history") {
		t.Errorf("past the size limit: %q", why)
	}
	if why := (Resets{}).Due(born, born.Add(1000*time.Hour), 1<<40); why != "" {
		t.Errorf("switched off, yet due: %q", why)
	}
}

func TestCopyTreeCopiesEverything(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	write(t, filepath.Join(from, "pg", "PG_VERSION"), "18\n")
	write(t, filepath.Join(from, "pg", "base", "1", "1259"), strings.Repeat("x", 100_000))
	write(t, filepath.Join(from, "history", "00000001.seg"), "records")
	os.MkdirAll(filepath.Join(from, "pg", "pg_notify"), 0o700) // empty folders count too
	if runtime.GOOS != "windows" {
		os.Chmod(filepath.Join(from, "pg"), 0o700)
		os.Chmod(filepath.Join(from, "pg", "PG_VERSION"), 0o600)
	}
	if err := CopyTree(from, to); err != nil {
		t.Fatal(err)
	}
	sameTree(t, from, to)
	if runtime.GOOS != "windows" {
		for _, p := range []string{"pg", filepath.Join("pg", "PG_VERSION")} {
			a, _ := os.Stat(filepath.Join(from, p))
			b, _ := os.Stat(filepath.Join(to, p))
			if a.Mode() != b.Mode() {
				t.Errorf("%s: mode %v, want %v (Postgres insists on its own)", p, b.Mode(), a.Mode())
			}
		}
	}
}

// townUnderTest is a Town with fake programs, short times and a fake clock that
// tests move on by hand.
type townUnderTest struct {
	*Town
	mu    sync.Mutex
	clock time.Time
	runs  int
	done  chan error
	stop  context.CancelFunc
}

func newTownUnderTest(t *testing.T, r Resets) *townUnderTest {
	home := t.TempDir()
	fresh := filepath.Join(home, "fresh")
	write(t, filepath.Join(fresh, "pg", "PG_VERSION"), "18\n")
	write(t, filepath.Join(fresh, "history", "00000001.seg"), "the baked town")
	tt := &townUnderTest{clock: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	tt.Town = &Town{
		Fresh:  fresh,
		Live:   filepath.Join(home, "live"),
		Resets: r,
		Gate:   NewGate(&url.URL{Scheme: "http", Host: "127.0.0.1:1"}),
		Log:    quiet(),
		Look:   5 * time.Millisecond,
		Now: func() time.Time {
			tt.mu.Lock()
			defer tt.mu.Unlock()
			return tt.clock
		},
		Run: func(ctx context.Context) error {
			tt.mu.Lock()
			tt.runs++
			tt.mu.Unlock()
			<-ctx.Done()
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	tt.done, tt.stop = make(chan error, 1), cancel
	go func() { tt.done <- tt.Keep(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-tt.done; err != nil {
			t.Error(err)
		}
	})
	waitFor(t, "the first run", func() bool { return tt.runCount() == 1 })
	return tt
}

func (tt *townUnderTest) runCount() int {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	return tt.runs
}

func (tt *townUnderTest) later(d time.Duration) {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	tt.clock = tt.clock.Add(d)
}

func TestTheTownStartsFreshAfterItsTime(t *testing.T) {
	tt := newTownUnderTest(t, Resets{Every: 30 * time.Minute})
	sameTree(t, tt.Fresh, tt.Live)
	// The town lives on: somebody struck a disaster.
	write(t, filepath.Join(tt.Live, "history", "00000001.seg"), "the baked town, and a disaster")
	write(t, filepath.Join(tt.Live, "history", "00000002.seg"), "and its undo")
	born := fresh(t, tt.Gate).Town

	tt.later(29 * time.Minute)
	time.Sleep(30 * time.Millisecond)
	if tt.runCount() != 1 {
		t.Fatal("started afresh before its time")
	}
	if got := fresh(t, tt.Gate).In; got != time.Minute.Milliseconds() {
		t.Errorf("a minute before, the page is told %d ms", got)
	}

	tt.later(time.Minute)
	waitFor(t, "a fresh start", func() bool { return tt.runCount() == 2 })
	sameTree(t, tt.Fresh, tt.Live)
	f := fresh(t, tt.Gate)
	if f.Town == born {
		t.Error("the page can't tell the new town from the old one")
	}
	if f.In != (30 * time.Minute).Milliseconds() {
		t.Errorf("after a fresh start, the next is in %d ms", f.In)
	}
}

func TestTheTownStartsFreshSoonerWhenTheHistoryIsTooBig(t *testing.T) {
	tt := newTownUnderTest(t, Resets{Every: 30 * time.Minute, MaxHistory: 1000})
	write(t, filepath.Join(tt.Live, "history", "00000002.seg"), strings.Repeat("r", 500))
	time.Sleep(30 * time.Millisecond)
	if tt.runCount() != 1 {
		t.Fatal("started afresh while the history was small")
	}
	write(t, filepath.Join(tt.Live, "history", "00000003.seg"), strings.Repeat("r", 600))
	waitFor(t, "a fresh start", func() bool { return tt.runCount() == 2 })
	sameTree(t, tt.Fresh, tt.Live)
}

func TestAKeptTownKeepsItsAge(t *testing.T) {
	// A container started again keeps its live town, and the clock goes on
	// from when that town was fresh, not from the new start.
	tt := newTownUnderTest(t, Resets{Every: 30 * time.Minute})
	write(t, filepath.Join(tt.Live, "history", "00000002.seg"), "a change")
	tt.stop()
	<-tt.done
	tt.done = make(chan error, 1)
	tt.done <- nil // for the cleanup of the first one

	tt.later(20 * time.Minute)
	again := &Town{Fresh: tt.Fresh, Live: tt.Live, Resets: tt.Resets, Gate: tt.Gate, Log: quiet(), Look: time.Millisecond,
		Now: tt.Now, Run: func(ctx context.Context) error { <-ctx.Done(); return nil }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- again.Keep(ctx) }()
	waitFor(t, "the gate to hear of the town", func() bool { return fresh(t, tt.Gate).In == (10 * time.Minute).Milliseconds() })
	if _, err := os.Stat(filepath.Join(tt.Live, "history", "00000002.seg")); err != nil {
		t.Error("the kept town lost its change")
	}
	cancel()
	<-done

	// One that is overdue starts fresh at once.
	tt.later(time.Hour)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- again.Keep(ctx) }()
	waitFor(t, "a fresh town", func() bool { return fresh(t, tt.Gate).In == (30 * time.Minute).Milliseconds() })
	sameTree(t, tt.Fresh, tt.Live)
	cancel()
	<-done
}

func TestTheGateSaysNothingOfResetsWhenThereAreNone(t *testing.T) {
	g := NewGate(&url.URL{Scheme: "http", Host: "127.0.0.1:1"})
	g.SetReady(false, "starting")
	res := httptest.NewRecorder()
	g.ServeHTTP(res, httptest.NewRequest("GET", "/api/fresh", nil))
	if res.Code == http.StatusOK {
		t.Errorf("/api/fresh answered %d without resets", res.Code)
	}
}

func fresh(t *testing.T, g *Gate) jsonFresh {
	t.Helper()
	res := httptest.NewRecorder()
	g.ServeHTTP(res, httptest.NewRequest("GET", "/api/fresh", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("/api/fresh: %d %s", res.Code, res.Body)
	}
	var f jsonFresh
	if err := json.Unmarshal(res.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sameTree fails unless both folders hold the same folders and files, leaving
// out the file where a live town keeps its age.
func sameTree(t *testing.T, a, b string) {
	t.Helper()
	list := func(root string) map[string]string {
		out := map[string]string{}
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(root, p)
			if rel == bornFile {
				return nil
			}
			if d.IsDir() {
				out[rel] = "folder"
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			out[rel] = string(data)
			return nil
		})
		return out
	}
	want, got := list(a), list(b)
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%s: %.40q, want %.40q", p, got[p], w)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("%s shouldn't be there", p)
		}
	}
}

func TestOnlyTheSizeLimitMeansNoTimeToShow(t *testing.T) {
	tt := newTownUnderTest(t, Resets{MaxHistory: 1 << 20})
	if f := fresh(t, tt.Gate); f.In != -1 || f.Every != 0 || f.MaxHistory != 1<<20 {
		t.Errorf("got %+v", f)
	}
}
