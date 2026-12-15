package basepath

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParse(t *testing.T) {
	good := map[string]string{
		"":               "/",
		"/":              "/",
		"  ":             "/",
		"/undo-town/":    "/undo-town/",
		"/undo-town":     "/undo-town/",
		"undo-town":      "/undo-town/",
		"/demos/town_2/": "/demos/town_2/",
		"/a.b~c/":        "/a.b~c/",
	}
	for in, want := range good {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"//", "/a//b/", "/../", "/a/./b", "/a b/", "/a?b/", "/a#b/", "/a%20b/", "http://x/", "/ü/", `/a\b/`} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %q, want an error", in, got)
		}
	}
}

// seen answers with the path it was given, so a test can see what was stripped.
var seen = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	io.WriteString(w, r.URL.Path+"|"+r.URL.RawQuery)
})

func ask(h http.Handler, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	return w
}

func TestUnderStripsTheBase(t *testing.T) {
	h := Under("/undo-town/", seen)
	for target, want := range map[string]string{
		"/undo-town/":                   "/|",
		"/undo-town/api/state?at=5":     "/api/state|at=5",
		"/undo-town/architecture":       "/architecture|",
		"/undo-town/undo-town/x":        "/undo-town/x|",
		"/undo-town/api/events?after=3": "/api/events|after=3",
	} {
		w := ask(h, target)
		if w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: got %d %q, want 200 %q", target, w.Code, w.Body.String(), want)
		}
	}
}

func TestUnderLeavesTheRestAlone(t *testing.T) {
	h := Under("/undo-town/", seen)
	for _, target := range []string{"/", "/api/state", "/healthz", "/undo-townx/", "/undo-towny", "/metrics", "/Undo-Town/"} {
		if w := ask(h, target); w.Code != http.StatusNotFound {
			t.Errorf("%s: got %d %q, want 404", target, w.Code, w.Body.String())
		}
	}
}

// The base without its last slash goes to the base, so relative links on the
// page work. The redirect is relative too, so it is right behind any proxy.
func TestUnderAddsTheLastSlash(t *testing.T) {
	h := Under("/demos/undo-town/", seen)
	w := ask(h, "/demos/undo-town?hour=22")
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "undo-town/?hour=22" {
		t.Fatalf("got %d to %q, want 308 to undo-town/?hour=22", w.Code, w.Header().Get("Location"))
	}
	w = ask(h, "/demos/undo-town")
	if w.Header().Get("Location") != "undo-town/" {
		t.Fatalf("got %q, want undo-town/", w.Header().Get("Location"))
	}
}

func TestUnderAtTheRootChangesNothing(t *testing.T) {
	h := Under("/", seen)
	if w := ask(h, "/api/state?x=1"); w.Body.String() != "/api/state|x=1" {
		t.Fatalf("got %q", w.Body.String())
	}
}

// An escaped path keeps its escaping when the base is taken off.
func TestUnderKeepsEscapes(t *testing.T) {
	var raw string
	h := Under("/undo-town/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { raw = r.URL.EscapedPath() }))
	ask(h, "/undo-town/api/undo/1%3B%20drop")
	if raw != "/api/undo/1%3B%20drop" {
		t.Fatalf("got %q", raw)
	}
}
