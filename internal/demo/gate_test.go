package demo

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, srv *httptest.Server, path string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

func TestHealthIs503UntilTheTownIsLive(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "town") }))
	defer backend.Close()
	u, _ := url.Parse(backend.URL)
	g := NewGate(u)
	srv := httptest.NewServer(g)
	defer srv.Close()

	res, body := get(t, srv, "/healthz")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("before the town is live /healthz said %d, want 503", res.StatusCode)
	}
	if !strings.Contains(body, "starting") {
		t.Errorf("the 503 should say why, got %q", body)
	}
	// Any other page says the town is waking up, and doesn't reach the recorder.
	res, body = get(t, srv, "/")
	if res.StatusCode != http.StatusServiceUnavailable || strings.Contains(body, "town\n") || body == "town" {
		t.Fatalf("before the town is live / gave %d %q", res.StatusCode, body)
	}
	if res.Header.Get("Retry-After") == "" {
		t.Error("the waking-up page should say when to try again")
	}

	g.SetReady(true, "")
	res, body = get(t, srv, "/healthz")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("once live /healthz said %d %q, want 200", res.StatusCode, body)
	}
	if _, body = get(t, srv, "/"); body != "town" {
		t.Fatalf("once live / should come from the recorder, got %q", body)
	}

	// If something stops later, the health check says so again.
	g.SetReady(false, "the recorder stopped")
	res, body = get(t, srv, "/healthz")
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "the recorder stopped") {
		t.Fatalf("after the recorder stopped /healthz gave %d %q", res.StatusCode, body)
	}
}

func TestTheGateKeepsTheHostAndStreams(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/host" {
			io.WriteString(w, r.Host)
			return
		}
		// A live stream: the first event must arrive long before the stream ends.
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: hello\ndata: 1\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer backend.Close()
	u, _ := url.Parse(backend.URL)
	g := NewGate(u)
	g.SetReady(true, "")
	srv := httptest.NewServer(g)
	defer srv.Close()

	// The recorder only answers its own host names, so the gate must pass the
	// visitor's one on, not its own way of reaching the recorder.
	req, _ := http.NewRequest("GET", srv.URL+"/host", nil)
	req.Host = "localhost:8080"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "localhost:8080" {
		t.Errorf("the recorder saw host %q, want the visitor's localhost:8080", body)
	}

	res, err = http.Get(srv.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	line := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(res.Body)
		s.Scan()
		line <- s.Text()
	}()
	select {
	case l := <-line:
		if l != "event: hello" {
			t.Errorf("first line of the stream: %q", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stream's first event was held back by the gate")
	}
}

func TestARecorderThatIsAwaySaysWakingUp(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	u, _ := url.Parse(backend.URL)
	backend.Close() // nobody answers there now
	g := NewGate(u)
	g.SetReady(true, "")
	srv := httptest.NewServer(g)
	defer srv.Close()
	res, _ := get(t, srv, "/api/state")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("with the recorder away the gate said %d, want 503", res.StatusCode)
	}
}
