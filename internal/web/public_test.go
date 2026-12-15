package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

// These tests prove the rules of public mode (see public.go), and that none of
// them apply when it is off. The database they are given isn't there, so any
// request that got as far as the database would fail with 502.

const nowhere = "postgres://nobody@127.0.0.1:1/none?connect_timeout=1"

// strikes remembers what the pretend disasters were asked.
type strikes struct {
	mu   sync.Mutex
	max  []int64
	fake func(id string, max int64) (int64, error)
}

func (f *strikes) strike(_ context.Context, id string, max int64) (int64, error) {
	f.mu.Lock()
	f.max = append(f.max, max)
	f.mu.Unlock()
	if f.fake != nil {
		return f.fake(id, max)
	}
	return 40, nil
}

// town starts a server, public if p.On, with pretend disasters.
func startTown(t *testing.T, p Public) (*history.Store, *httptest.Server, *Server, *strikes) {
	t.Helper()
	return startTownAt(t, p, "/")
}

// startTownAt is startTown under a base path such as /undo-town/.
func startTownAt(t *testing.T, p Public, base string) (*history.Store, *httptest.Server, *Server, *strikes) {
	t.Helper()
	store, err := history.Open(t.TempDir(), history.Options{Everyday: town.Signature})
	if err != nil {
		t.Fatal(err)
	}
	st := history.NewState("sys", []history.Table{{Name: "trees", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "kind"}}}})
	st.Time = time.UnixMilli(1000)
	if err := store.Begin(st, "Recording started", false); err != nil {
		t.Fatal(err)
	}
	s := New(store, recorder.New("", store, slog.Default()), nowhere, slog.New(slog.DiscardHandler))
	f := &strikes{}
	s.strikeWith = f.strike
	s.GoPublic(p)
	s.Base = base
	srv := httptest.NewUnstartedServer(s.Handler())
	srv.Config = newServer("", srv.Config.Handler, p)
	srv.Start()
	t.Cleanup(func() { srv.Close(); store.Close() })
	return store, srv, s, f
}

// small is public mode with limits small enough to reach in a test.
func small() Public {
	p := PublicDefaults()
	p.MaxRows = 3
	p.MaxStreams = 2
	p.PerClient = Rate{Burst: 2, Every: time.Hour}
	p.Overall = Rate{Burst: 100, Every: time.Hour}
	return p
}

type answer struct {
	code int
	body string
	head http.Header
}

func ask(t *testing.T, method, url string, headers ...string) answer {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i] == "Host" {
			req.Host = headers[i+1]
		} else {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return answer{res.StatusCode, strings.TrimSpace(string(body)), res.Header}
}

func TestPublicModeComesFromTheEnvironment(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	if p, err := PublicFromEnv(env(nil)); err != nil || p.On || p.BehindProxy {
		t.Errorf("unset: %+v, %v", p, err)
	}
	if p, err := PublicFromEnv(env(map[string]string{"PUBLIC_MODE": "false", "BEHIND_PROXY": "1"})); err != nil || p.On {
		t.Errorf("off: %+v, %v", p, err)
	}
	p, err := PublicFromEnv(env(map[string]string{"PUBLIC_MODE": "1"}))
	if err != nil || !p.On || p.BehindProxy || p.MaxRows != 2000 || p.MaxStreams == 0 || p.PerClient.Burst == 0 || p.Overall.Burst == 0 {
		t.Errorf("on: %+v, %v", p, err)
	}
	if p, err := PublicFromEnv(env(map[string]string{"PUBLIC_MODE": "true", "BEHIND_PROXY": "true"})); err != nil || !p.On || !p.BehindProxy {
		t.Errorf("behind a proxy: %+v, %v", p, err)
	}
	if p, err := PublicFromEnv(env(map[string]string{"PUBLIC_MODE": "1", "STREAM_IDLE": "30s"})); err != nil || p.StreamIdle != 30*time.Second {
		t.Errorf("stream idle: %+v, %v", p, err)
	}
	for _, bad := range []map[string]string{{"PUBLIC_MODE": "yes please"}, {"PUBLIC_MODE": "1", "BEHIND_PROXY": "cloudflare"}, {"PUBLIC_MODE": "1", "STREAM_IDLE": "10"}, {"PUBLIC_MODE": "1", "STREAM_IDLE": "1ms"}} {
		if _, err := PublicFromEnv(env(bad)); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
}

// Locally, the town answers only on localhost and serves /metrics. In public
// mode it answers any name, because a website sits in front, and /metrics is
// a 404.
func TestHostNamesAndMetrics(t *testing.T) {
	_, local, _, _ := startTown(t, Public{})
	_, public, _, _ := startTown(t, small())
	for _, c := range []struct {
		srv        *httptest.Server
		path, host string
		want       int
	}{
		{local, "/api/history", "", 200},
		{local, "/api/history", "town.example.com", 403},
		{local, "/metrics", "", 200},
		{public, "/api/history", "town.example.com", 200},
		{public, "/", "town.example.com", 200},
		{public, "/api/history", "", 200},
		{public, "/metrics", "", 404},
		{public, "/metrics", "town.example.com", 404},
	} {
		h := []string{}
		if c.host != "" {
			h = []string{"Host", c.host}
		}
		if a := ask(t, "GET", c.srv.URL+c.path, h...); a.code != c.want {
			t.Errorf("%s %s (host %q): %d, want %d", map[bool]string{true: "public", false: "local"}[c.srv == public], c.path, c.host, a.code, c.want)
		}
	}
	if a := ask(t, "GET", public.URL+"/", "Host", "town.example.com"); a.head.Get("Content-Security-Policy") == "" || a.head.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("public answers should keep the safety headers: %v", a.head)
	}
}

// Another site can't make a visitor's browser strike a disaster, in either mode.
func TestCrossOriginPostsAreRefused(t *testing.T) {
	for _, p := range []Public{{}, small()} {
		_, srv, _, f := startTown(t, p)
		host := strings.TrimPrefix(srv.URL, "http://")
		if p.On {
			host = "town.example.com"
		}
		for _, h := range [][]string{
			{"Host", host, "Sec-Fetch-Site", "cross-site"},
			{"Host", host, "Sec-Fetch-Site", "same-site"},
			{"Host", host, "Origin", "https://evil.example"},
		} {
			if a := ask(t, "POST", srv.URL+"/api/disasters/delete-buildings", h...); a.code != http.StatusForbidden {
				t.Errorf("public %v, %v: %d %s", p.On, h, a.code, a.body)
			}
		}
		if len(f.max) != 0 {
			t.Errorf("public %v: a disaster struck from another site", p.On)
		}
		if a := ask(t, "POST", srv.URL+"/api/disasters/delete-buildings", "Host", host, "Sec-Fetch-Site", "same-origin"); a.code != 200 {
			t.Errorf("public %v: our own page was refused: %d %s", p.On, a.code, a.body)
		}
		if a := ask(t, "POST", srv.URL+"/api/disasters/delete-buildings", "Host", host, "Origin", "http://"+host); a.code != 200 {
			t.Errorf("public %v: our own origin was refused: %d %s", p.On, a.code, a.body)
		}
	}
}

// In public mode a disaster is told the row cap, and refused when it would go
// over. (That the cap holds in a real database is TestDisastersStayWithinTheirReach,
// in internal/town.) Locally there is no cap.
func TestDisastersAreCapped(t *testing.T) {
	_, local, _, lf := startTown(t, Public{})
	_, public, _, pf := startTown(t, small())
	for _, srv := range []*httptest.Server{local, public} {
		if a := ask(t, "POST", srv.URL+"/api/disasters/paint-roofs"); a.code != 200 {
			t.Fatalf("%d %s", a.code, a.body)
		}
	}
	if !slices.Equal(lf.max, []int64{0}) || !slices.Equal(pf.max, []int64{3}) {
		t.Errorf("caps asked for: local %v, public %v", lf.max, pf.max)
	}
	pf.fake = func(id string, max int64) (int64, error) { return 0, town.TooBig{Rows: 250, Max: max} }
	a := ask(t, "POST", public.URL+"/api/disasters/delete-buildings")
	if a.code != http.StatusConflict || !strings.Contains(a.body, "at most 3") {
		t.Errorf("over the cap: %d %s", a.code, a.body)
	}
	// Every disaster on offer has a reach to check against the cap.
	var list []town.Disaster
	if a := ask(t, "GET", public.URL+"/api/disasters"); a.code != 200 || strings.Contains(a.body, "count(") {
		t.Errorf("the list shouldn't carry the reach queries: %s", a.body)
	}
	for _, d := range town.Disasters {
		if d.Reach == "" {
			t.Errorf("%s has no reach, so the cap couldn't be checked", d.ID)
		}
		list = append(list, d)
	}
	if len(list) == 0 {
		t.Fatal("no disasters")
	}
}

// Unknown disasters are a 404, in both modes, and are refused before the
// database is asked anything (it isn't there, which would be a 502).
func TestUnknownDisastersAreRefused(t *testing.T) {
	roomy := small()
	roomy.PerClient = Rate{Burst: 100, Every: time.Second}
	for _, p := range []Public{{}, roomy} {
		_, srv, s, _ := startTown(t, p)
		s.strikeWith = s.strikeInDatabase
		for _, id := range []string{"nope", "DELETE%20FROM%20people", "delete-buildings;DROP%20TABLE%20people", "%27%3B--"} {
			if a := ask(t, "POST", srv.URL+"/api/disasters/"+id); a.code != http.StatusNotFound || a.body != "There is no such disaster." {
				t.Errorf("public %v, %s: %d %s", p.On, id, a.code, a.body)
			}
		}
	}
}

// An undo or restore over the cap is refused with a sentence the page shows,
// before the database is asked anything.
func TestUndoIsCapped(t *testing.T) {
	store, srv, _, _ := startTown(t, small())
	plant(t, store, 1)
	small := store.Last()
	var many []history.Change
	for i := range 4 {
		many = append(many, history.Change{Table: "trees", Op: history.Insert, New: history.Row{history.Text(fmt.Sprint(100 + i)), history.Text("oak")}})
	}
	store.Append(&history.Record{Kind: history.Txn, LSN: 100, Changes: many})
	if err := store.Sync(); err != nil {
		t.Fatal(err)
	}
	big := store.Last()
	if a := ask(t, "POST", fmt.Sprintf("%s/api/undo/%d", srv.URL, big)); a.code != http.StatusConflict || !strings.Contains(a.body, "4 rows") || !strings.Contains(a.body, "at most 3") {
		t.Errorf("undo of 4 rows: %d %s", a.code, a.body)
	}
	// One row is within the cap, so it goes on to the database (which isn't there).
	if a := ask(t, "POST", fmt.Sprintf("%s/api/undo/%d", srv.URL, small)); a.code != http.StatusBadGateway {
		t.Errorf("undo of 1 row: %d %s", a.code, a.body)
	}
	// And locally there is no cap at all.
	store2, local, _, _ := startTown(t, Public{})
	store2.Append(&history.Record{Kind: history.Txn, LSN: 100, Changes: many})
	store2.Sync()
	if a := ask(t, "POST", fmt.Sprintf("%s/api/undo/%d", local.URL, store2.Last())); a.code != http.StatusBadGateway {
		t.Errorf("local undo of 4 rows: %d %s", a.code, a.body)
	}
}

// POSTs over the limits get 429 with Retry-After and a sentence, both per
// visitor and for everybody together. GETs aren't limited.
func TestPostsAreRateLimited(t *testing.T) {
	_, srv, _, _ := startTown(t, small())
	post := func(h ...string) answer { return ask(t, "POST", srv.URL+"/api/disasters/paint-roofs", h...) }
	for i := range 2 {
		if a := post(); a.code != 200 {
			t.Fatalf("post %d: %d %s", i, a.code, a.body)
		}
	}
	a := post()
	if a.code != http.StatusTooManyRequests || a.head.Get("Retry-After") == "" || !strings.Contains(a.body, "Easy there") {
		t.Errorf("third post: %d %q %s", a.code, a.head.Get("Retry-After"), a.body)
	}
	if a := ask(t, "GET", srv.URL+"/api/disasters"); a.code != 200 {
		t.Errorf("GETs shouldn't be limited: %d", a.code)
	}
	// Without the behind-proxy setting, CF-Connecting-IP is anybody's to send,
	// so it doesn't make a new visitor.
	if a := post("CF-Connecting-IP", "203.0.113.9"); a.code != http.StatusTooManyRequests {
		t.Errorf("a made-up CF-Connecting-IP got through: %d", a.code)
	}

	// Behind the proxy, it does, and everybody together has a limit too.
	p := small()
	p.BehindProxy = true
	p.PerClient = Rate{Burst: 2, Every: time.Hour}
	p.Overall = Rate{Burst: 5, Every: time.Hour}
	_, srv, _, _ = startTown(t, p)
	post = func(h ...string) answer { return ask(t, "POST", srv.URL+"/api/townsfolk/resume", h...) }
	codes := []int{}
	for i := range 3 {
		for _, ip := range []string{"203.0.113.1", "203.0.113.2"} {
			codes = append(codes, post("CF-Connecting-IP", ip).code)
			_ = i
		}
	}
	// 1 and 2 have two each; the third round is over their own limit.
	if want := []int{502, 502, 502, 502, 429, 429}; !slices.Equal(codes, want) {
		t.Errorf("per visitor behind the proxy: %v, want %v", codes, want)
	}
	if a := post("CF-Connecting-IP", "203.0.113.3"); a.code != http.StatusBadGateway {
		t.Errorf("the fifth POST from a new visitor: %d %s", a.code, a.body)
	}
	a = post("CF-Connecting-IP", "203.0.113.4")
	if a.code != http.StatusTooManyRequests || !strings.Contains(a.body, "Lots of visitors") {
		t.Errorf("over everybody's limit: %d %s", a.code, a.body)
	}
}

func TestLimiterFillsUpAgain(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(Rate{Burst: 2, Every: 2 * time.Second}, Rate{Burst: 3, Every: time.Second})
	l.now = func() time.Time { return now }
	try := func(who string) bool { w, _ := l.allow(who); return w == 0 }
	if !try("a") || !try("a") || try("a") {
		t.Fatal("a should get exactly two")
	}
	if w, everybody := l.allow("a"); everybody || w != 2*time.Second {
		t.Errorf("a should wait 2s for its own bucket, got %v (everybody %v)", w, everybody)
	}
	if !try("b") || try("c") {
		t.Fatal("everybody together gets three")
	}
	now = now.Add(time.Second)
	if try("a") || !try("c") {
		t.Error("after 1s: a still waits, everybody has one more")
	}
	now = now.Add(time.Second)
	if !try("a") {
		t.Error("after 2s a has one again")
	}
	// Visitors are forgotten once their buckets are full, when there are too many.
	l.most = 3
	now = now.Add(time.Hour)
	if !try("d") || len(l.clients) != 1 {
		t.Errorf("full buckets should have been forgotten: %d left", len(l.clients))
	}
}

func TestWhoIsTheVisitor(t *testing.T) {
	req := func(remote string, h ...string) *http.Request {
		r := httptest.NewRequest("POST", "/api/undo/1", nil)
		r.RemoteAddr = remote
		for i := 0; i+1 < len(h); i += 2 {
			r.Header.Add(h[i], h[i+1])
		}
		return r
	}
	direct, behind := Public{On: true}, Public{On: true, BehindProxy: true}
	for _, c := range []struct {
		p    Public
		r    *http.Request
		want string
	}{
		{direct, req("198.51.100.7:5000"), "198.51.100.7"},
		{direct, req("198.51.100.7:5000", "CF-Connecting-IP", "203.0.113.1"), "198.51.100.7"},
		{direct, req("198.51.100.7:5000", "X-Forwarded-For", "203.0.113.1"), "198.51.100.7"}, // not from our front door
		{direct, req("127.0.0.1:5000", "X-Forwarded-For", "198.51.100.7"), "198.51.100.7"},   // through the front door
		{direct, req("127.0.0.1:5000", "X-Forwarded-For", "203.0.113.1, 198.51.100.7"), "198.51.100.7"},
		{direct, req("127.0.0.1:5000"), "127.0.0.1"},
		{behind, req("127.0.0.1:5000", "CF-Connecting-IP", "203.0.113.1", "X-Forwarded-For", "198.51.100.7"), "203.0.113.1"},
		{behind, req("198.51.100.7:5000", "CF-Connecting-IP", "not an address"), "198.51.100.7"},
		{behind, req("198.51.100.7:5000", "CF-Connecting-IP", "2001:db8:1:2:3:4:5:6"), "2001:db8:1:2::/64"},
		{behind, req("198.51.100.7:5000", "CF-Connecting-IP", "2001:db8:1:2:ffff::1"), "2001:db8:1:2::/64"},
		{direct, req("[::ffff:198.51.100.7]:5000"), "198.51.100.7"},
	} {
		if got := c.p.client(c.r); got != c.want {
			t.Errorf("%s %v (behind %v): %s, want %s", c.r.RemoteAddr, c.r.Header, c.p.BehindProxy, got, c.want)
		}
	}
}

// The page never sends a body or a long address, so bigger requests are refused.
func TestOversizedRequestsAreRefused(t *testing.T) {
	_, srv, _, f := startTown(t, small())
	send := func(body io.Reader, length int64, path string, h ...string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+path, body)
		req.ContentLength = length
		for i := 0; i+1 < len(h); i += 2 {
			req.Header.Set(h[i], h[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	big := strings.Repeat("x", 4<<10)
	if code := send(strings.NewReader(big), int64(len(big)), "/api/disasters/paint-roofs"); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a 4 KiB body: %d", code)
	}
	if code := send(io.MultiReader(strings.NewReader(big)), -1, "/api/disasters/paint-roofs"); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a 4 KiB body without a length: %d", code)
	}
	if code := send(nil, 0, "/api/disasters/paint-roofs?x="+big); code != http.StatusRequestURITooLong {
		t.Errorf("a 4 KiB address: %d", code)
	}
	if code := send(nil, 0, "/api/disasters/paint-roofs", "X-Junk", strings.Repeat("y", 16<<10)); code != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("16 KiB of headers: %d", code)
	}
	if len(f.max) != 0 {
		t.Errorf("an oversized request struck a disaster")
	}
	if code := send(strings.NewReader("{}"), 2, "/api/disasters/paint-roofs"); code != 200 {
		t.Errorf("a tiny body is fine: %d", code)
	}
	// Locally nothing changed: a long address is fine.
	_, local, _, _ := startTown(t, Public{})
	if a := ask(t, "GET", local.URL+"/api/history?x="+big); a.code != 200 {
		t.Errorf("local, long address: %d", a.code)
	}
}

// Only so many live streams at once. One more is told to come back later, and
// gets its place once another stream ends.
func TestLiveStreamsAreCapped(t *testing.T) {
	_, srv, s, _ := startTown(t, small())
	open := func() (*http.Response, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/events", nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res, func() { cancel(); res.Body.Close() }
	}
	first, closeFirst := open()
	second, closeSecond := open()
	defer closeSecond()
	if first.StatusCode != 200 || second.StatusCode != 200 {
		t.Fatalf("%d, %d", first.StatusCode, second.StatusCode)
	}
	third, closeThird := open()
	if third.StatusCode != http.StatusServiceUnavailable || third.Header.Get("Retry-After") == "" {
		t.Errorf("a third stream: %d", third.StatusCode)
	}
	closeThird()
	closeFirst()
	for end := time.Now().Add(5 * time.Second); s.watching.Load() > 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("still %d streams", s.watching.Load())
		}
	}
	again, closeAgain := open()
	defer closeAgain()
	if again.StatusCode != 200 {
		t.Errorf("after one closed: %d", again.StatusCode)
	}
}

// A stream ends after StreamIdle with a "bye", which tells the page to wait
// for somebody to use it before it opens another. Locally streams don't end.
func TestIdleStreamsAreClosed(t *testing.T) {
	p := small()
	p.StreamIdle = 300 * time.Millisecond
	_, srv, _, _ := startTown(t, p)
	_, local, _, _ := startTown(t, Public{})
	read := func(url string) (string, time.Duration) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", url+"/api/events", nil)
		begun := time.Now()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body) // until the stream ends, or the 2s are up
		return string(body), time.Since(begun)
	}
	body, took := read(srv.URL)
	if !strings.Contains(body, "event: bye\ndata: 300\n") || took < 300*time.Millisecond || took > 1500*time.Millisecond {
		t.Errorf("public: ended after %v with %q", took, body)
	}
	body, took = read(local.URL)
	if strings.Contains(body, "bye") || took < 2*time.Second {
		t.Errorf("local: ended after %v with %q", took, body)
	}
}

// No request runs SQL from the caller, in either mode. The POSTs are the only
// requests that change the database, so the list of them is fixed here: a new
// one fails this test until somebody has looked at what it takes. Each one is
// then sent SQL in every place it could carry some, and must turn it away
// before the database is asked anything (it isn't there: that would be 502).
func TestPostsTakeNoSQL(t *testing.T) {
	s := New(nil, nil, nowhere, slog.New(slog.DiscardHandler))
	var posts []string
	for _, r := range s.routes(nil) {
		if strings.HasPrefix(r.pattern, "POST ") {
			posts = append(posts, r.pattern)
		}
	}
	want := []string{
		"POST /api/disasters/{id}",   // a preset, by its id
		"POST /api/undo/{seq}",       // a record number; maybe a table and key
		"POST /api/restore/{seq}",    // the same
		"POST /api/townsfolk/pause",  // nothing
		"POST /api/townsfolk/resume", // nothing
	}
	if !slices.Equal(posts, want) {
		t.Fatalf("the POSTs are now %q.\nCheck that none of them takes SQL, then update this test.", posts)
	}

	sql := "DELETE FROM people; --"
	esc := strings.NewReplacer(" ", "%20", ";", "%3B").Replace(sql)
	roomy := small()
	roomy.PerClient = Rate{Burst: 100, Every: time.Second}
	for _, p := range []Public{{}, roomy} {
		store, srv, s, f := startTown(t, p)
		s.strikeWith = s.strikeInDatabase
		plant(t, store, 1)
		seq := store.Last()
		for _, path := range []string{
			"/api/disasters/" + esc,
			"/api/disasters/paint-roofs%3B%20" + esc,
			"/api/undo/" + esc,
			fmt.Sprintf("/api/undo/%d%%3B%s", seq, esc),
			fmt.Sprintf("/api/undo/%d?table=%s&key=1", seq, esc),
			fmt.Sprintf("/api/undo/%d?table=trees%%3B%s&key=1", seq, esc),
			fmt.Sprintf("/api/undo/%d?table=trees&key=%s", seq, esc),
			fmt.Sprintf("/api/undo/%d?sql=%s", seq, esc),
			fmt.Sprintf("/api/restore/%d?table=%s", seq, esc),
			fmt.Sprintf("/api/restore/%d?table=trees&key=%s", seq, esc),
			fmt.Sprintf("/api/restore/%d?sql=%s", seq, esc),
		} {
			a := ask(t, "POST", srv.URL+path)
			if a.code < 400 || a.code >= 500 {
				t.Errorf("public %v, %s: %d %s", p.On, path, a.code, a.body)
			}
		}
		if len(f.max) != 0 {
			t.Errorf("public %v: a disaster struck", p.On)
		}
	}
}
