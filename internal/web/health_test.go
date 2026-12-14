package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

// /healthz answers 200 only while the recorder is following the change feed,
// so a supervisor (or Docker) can tell a town that is live from one that is
// still starting or has lost its database.
func TestHealthFollowsTheRecorder(t *testing.T) {
	store, err := history.Open(t.TempDir(), history.Options{Everyday: town.Signature})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := New(store, recorder.New("", store, slog.Default()), "postgres://nobody@127.0.0.1:1/none", slog.Default())
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	check := func(want int, says string) {
		t.Helper()
		res, err := http.Get(srv.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || !strings.Contains(string(body), says) {
			t.Fatalf("/healthz gave %d %q, want %d with %q", res.StatusCode, body, want, says)
		}
	}
	check(http.StatusServiceUnavailable, "starting")
	s.status = func() recorder.Status { return recorder.Status{State: "recording"} }
	check(http.StatusOK, "recording")
	s.status = func() recorder.Status { return recorder.Status{State: "waiting", Detail: "Can't reach the database."} }
	check(http.StatusServiceUnavailable, "Can't reach the database.")
}
