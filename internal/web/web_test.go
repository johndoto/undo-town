package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"undo-town/internal/history"
	"undo-town/internal/recorder"
)

func setup(t *testing.T) (*history.Store, *httptest.Server) {
	t.Helper()
	store, err := history.Open(t.TempDir(), history.Options{})
	if err != nil {
		t.Fatal(err)
	}
	st := history.NewState("sys", []history.Table{{Name: "trees", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "kind"}}}})
	st.Time = time.UnixMilli(1000)
	if err := store.Begin(st, "Recording started", false); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(store, recorder.New("", store, slog.Default()), slog.Default()).Handler())
	t.Cleanup(func() { srv.Close(); store.Close() })
	return store, srv
}

func plant(t *testing.T, s *history.Store, n int) {
	t.Helper()
	first := int(s.Last())
	for i := range n {
		s.Append(&history.Record{Kind: history.Txn, LSN: uint64(first + i + 1), Changes: []history.Change{
			{Table: "trees", Op: history.Insert, New: history.Row{history.Text(fmt.Sprint(first + i)), history.Text("<b>oak")}}}})
	}
	if err := s.Sync(); err != nil {
		t.Fatal(err)
	}
}

type event struct{ id, name, data string }

func listen(t *testing.T, url string) func(name string) event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	sc := bufio.NewScanner(res.Body)
	return func(name string) event {
		var e event
		for sc.Scan() {
			k, v, _ := strings.Cut(sc.Text(), ": ")
			switch k {
			case "id":
				e.id = v
			case "event":
				e.name = v
			case "data":
				e.data = v
			case "":
				if e.name == name {
					return e
				}
				e = event{}
			}
		}
		t.Fatalf("the stream ended before a %q event: %v", name, sc.Err())
		return e
	}
}

func TestStreamHasNoHoles(t *testing.T) {
	store, srv := setup(t)
	plant(t, store, 3)
	next := listen(t, srv.URL+"/api/events?after=2") // the page has records 1 and 2
	for _, want := range []string{"3", "4"} {
		if e := next("record"); e.id != want {
			t.Fatalf("got %s, want %s", e.id, want)
		}
	}
	plant(t, store, 1)
	if e := next("record"); e.id != "5" || !strings.Contains(e.data, `"text":"Planted`) {
		t.Fatalf("%+v", e)
	}
	plant(t, store, maxBehind+1)
	if e := next("reload"); e.id != fmt.Sprint(5+maxBehind+1) {
		t.Fatalf("a page far behind should start afresh: %+v", e)
	}
}

func TestStateAndHistory(t *testing.T) {
	store, srv := setup(t)
	plant(t, store, 60)
	get := func(path string, v any) {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	var st struct {
		Seq    int
		Tables map[string]struct{ Rows []map[string]string }
	}
	get("/api/state", &st)
	if st.Seq != 61 || len(st.Tables["trees"].Rows) != 60 || st.Tables["trees"].Rows[0]["kind"] != "<b>oak" {
		t.Fatalf("%+v", st)
	}
	// Paging back must reach every record.
	seen, before := 0, 0
	for {
		var page []jsonRecord
		get(fmt.Sprintf("/api/history?limit=25&before=%d", before), &page)
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			if want := 61 - seen; int(r.Seq) != want {
				t.Fatalf("got record %d, want %d", r.Seq, want)
			}
			seen++
		}
		before = int(page[len(page)-1].Seq)
	}
	if seen != 61 {
		t.Fatalf("listed %d of 61", seen)
	}
}

func TestOtherHostNamesAreRefused(t *testing.T) {
	_, srv := setup(t)
	req, _ := http.NewRequest("GET", srv.URL+"/api/state", nil)
	req.Host = "evil.example"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatal(res.Status)
	}
}
