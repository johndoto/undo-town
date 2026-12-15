package web

import (
	"context"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Under a base path every route is there with the base in front, and nothing
// is left at the root. Public mode's rules hold there too.
func TestEverythingLivesUnderTheBasePath(t *testing.T) {
	for _, p := range []Public{{}, small()} {
		mode := map[bool]string{true: "public", false: "local"}[p.On]
		_, srv, _, _ := startTownAt(t, p, "/undo-town/")
		metrics := 200
		if p.On {
			metrics = 404
		}
		for _, c := range []struct {
			path string
			want int
			has  string
		}{
			{"/undo-town/", 200, "How it works"},
			{"/undo-town/architecture", 200, "Back to the town"},
			{"/undo-town/style.css", 200, ""},
			{"/undo-town/main.js", 200, ""},
			{"/undo-town/icon.svg", 200, ""},
			{"/undo-town/town.map", 200, ""},
			{"/undo-town/api/history", 200, "Recording started"},
			{"/undo-town/api/disasters", 200, "delete-buildings"},
			{"/undo-town/api/about", 200, "psql"},
			{"/undo-town/api/townsfolk", 0, ""}, // no database here: whatever it says, it is there
			{"/undo-town/healthz", 503, "starting"},
			{"/undo-town/metrics", metrics, ""},
			{"/", 404, ""},
			{"/api/history", 404, ""},
			{"/architecture", 404, ""},
			{"/healthz", 404, ""},
			{"/metrics", 404, ""},
			{"/undo-townx/api/history", 404, ""},
		} {
			a := ask(t, "GET", srv.URL+c.path)
			if c.want == 0 {
				if a.code == 404 {
					t.Errorf("%s %s: 404", mode, c.path)
				}
				continue
			}
			if a.code != c.want || !strings.Contains(a.body, c.has) {
				t.Errorf("%s %s: %d %.80q, want %d with %q", mode, c.path, a.code, a.body, c.want, c.has)
			}
		}

		// The base without its slash leads to it, so the page's relative
		// links work.
		req, _ := http.NewRequest("GET", srv.URL+"/undo-town?hour=22", nil)
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusPermanentRedirect || res.Header.Get("Location") != "undo-town/?hour=22" {
			t.Errorf("%s /undo-town: %d to %q", mode, res.StatusCode, res.Header.Get("Location"))
		}

		// Disasters: from our own page yes, from another site no.
		if a := ask(t, "POST", srv.URL+"/undo-town/api/disasters/paint-roofs", "Sec-Fetch-Site", "same-origin"); a.code != 200 {
			t.Errorf("%s: a disaster from the page under the base: %d %q", mode, a.code, a.body)
		}
		if a := ask(t, "POST", srv.URL+"/undo-town/api/disasters/paint-roofs", "Origin", "https://elsewhere.example"); a.code != http.StatusForbidden {
			t.Errorf("%s: a cross-origin disaster under the base: %d", mode, a.code)
		}
		if a := ask(t, "POST", srv.URL+"/api/disasters/paint-roofs", "Sec-Fetch-Site", "same-origin"); a.code != 404 {
			t.Errorf("%s: a disaster outside the base: %d", mode, a.code)
		}

		// The live stream.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ = http.NewRequestWithContext(ctx, "GET", srv.URL+"/undo-town/api/events?after=0", nil)
		res, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Errorf("%s: the live stream under the base: %d %s", mode, res.StatusCode, res.Header.Get("Content-Type"))
		}
		res.Body.Close()
		cancel()
	}
}

// The pages never name a path from the root. They ask with relative URLs, so
// the browser puts the base path in front by itself. A "/api/..." would skip
// the base and miss the town.
func TestThePagesAskWithRelativeURLs(t *testing.T) {
	rooted := regexp.MustCompile("(?:fetch|EventSource|post|repair|import)\\s*\\(\\s*['\"`]/|(?:href|src|action)\\s*=\\s*['\"]/|url\\(\\s*['\"]?/|location(?:\\.href)?\\s*=\\s*['\"`]/|from\\s+['\"]/")
	n := 0
	err := fs.WalkDir(static, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := static.ReadFile(path)
		if err != nil {
			return err
		}
		n++
		for i, line := range strings.Split(string(b), "\n") {
			if m := rooted.FindString(line); m != "" {
				t.Errorf("%s:%d asks from the root (%q): %s", path, i+1, m, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil || n < 10 {
		t.Fatalf("looked at %d files: %v", n, err)
	}
}
