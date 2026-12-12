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
	srv := httptest.NewServer(New(store, recorder.New("", store, slog.Default()), "postgres://nobody@127.0.0.1:1/none", slog.Default()).Handler())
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

func post(t *testing.T, url string, header ...string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", url, nil)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestOnlyOurOwnPageMayChangeThings(t *testing.T) {
	_, srv := setup(t)
	for _, path := range []string{"/api/undo/1", "/api/disasters/nonsense"} {
		if got := post(t, srv.URL+path, "Origin", "https://evil.example"); got != http.StatusForbidden {
			t.Errorf("%s from another site: %d", path, got)
		}
		if got := post(t, srv.URL+path, "Sec-Fetch-Site", "cross-site"); got != http.StatusForbidden {
			t.Errorf("%s from another site: %d", path, got)
		}
		if got := post(t, srv.URL+path, "Origin", srv.URL); got == http.StatusForbidden {
			t.Errorf("%s from our own page was refused", path)
		}
	}
	// A link or a picture on another site can only GET.
	res, err := http.Get(srv.URL + "/api/undo/1")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusOK {
		t.Error("undo must not answer to GET")
	}
}

func TestUndoMarks(t *testing.T) {
	store, srv := setup(t)
	sign := func(label string) {
		t.Helper()
		n := store.Last()
		store.Append(&history.Record{Kind: history.Txn, LSN: n + 1, Label: label, Changes: []history.Change{
			{Table: "trees", Op: history.Insert, New: history.Row{history.Text(fmt.Sprint(n)), history.Text("oak")}}}})
		if err := store.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	sign("townsfolk")                                    // 2
	sign(history.UndoLabel(2, true, "One was too far.")) // 3
	next := listen(t, srv.URL+"/api/events?after=1")
	var r jsonRecord
	json.Unmarshal([]byte(next("record").data), &r)
	if !r.Townsfolk || r.Undone != "partly" {
		t.Errorf("%+v", r)
	}
	r = jsonRecord{}
	json.Unmarshal([]byte(next("record").data), &r)
	if r.Townsfolk || r.Undoes != 2 || r.Left != "One was too far." || len(r.Marks) != 1 || r.Marks[0] != (jsonMark{2, "partly"}) {
		t.Errorf("%+v", r)
	}
	sign(history.UndoLabel(3, false, "")) // 4
	r = jsonRecord{}
	json.Unmarshal([]byte(next("record").data), &r)
	if len(r.Marks) != 2 || r.Marks[0] != (jsonMark{3, "yes"}) || r.Marks[1] != (jsonMark{2, ""}) {
		t.Errorf("%+v", r.Marks)
	}
}

func TestChangesWithoutADifferenceAreMarked(t *testing.T) {
	store, srv := setup(t)
	plant(t, store, 2) // 2 and 3: trees 1 and 2
	update := func(from, to string) {
		t.Helper()
		r := &history.Record{Kind: history.Txn, LSN: store.Last() + 1}
		for _, id := range []string{"1", "2"} {
			r.Changes = append(r.Changes, history.Change{Table: "trees", Op: history.Update,
				Old: history.Row{history.Text(id), history.Text(from)}, New: history.Row{history.Text(id), history.Text(to)}})
		}
		store.Append(r)
		if err := store.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	update("<b>oak", "pine") // 4
	update("pine", "pine")   // 5
	next := listen(t, srv.URL+"/api/events?after=3")
	for _, want := range []jsonRecord{{Same: false, Text: "Set kind to pine for 2 trees"}, {Same: true, Text: "Saved 2 trees again, with no difference"}} {
		var r jsonRecord
		json.Unmarshal([]byte(next("record").data), &r)
		if r.Same != want.Same || r.Text != want.Text || r.Total != 2 {
			t.Errorf("got %v %q, %d rows; want %v %q", r.Same, r.Text, r.Total, want.Same, want.Text)
		}
	}
}
