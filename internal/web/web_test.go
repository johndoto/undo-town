package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

func setup(t *testing.T) (*history.Store, *httptest.Server) {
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
	for _, path := range []string{"/api/undo/1", "/api/restore/1?table=trees", "/api/disasters/nonsense"} {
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

// The server in these tests has no database at all: its address leads nowhere. So
// whatever works here can't be touching the live town.
func TestRewind(t *testing.T) {
	store, srv := setup(t)
	write := func(sec int, label string, cs ...history.Change) {
		t.Helper()
		store.Append(&history.Record{Kind: history.Txn, LSN: store.Last() + 1, Time: time.Unix(int64(sec), 0), Label: label, Changes: cs})
		if err := store.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	tree := func(id, kind string) history.Row { return history.Row{history.Text(id), history.Text(kind)} }
	write(10, "townsfolk", history.Change{Table: "trees", Op: history.Insert, New: tree("1", "oak")})                          // 2
	write(20, "townsfolk", history.Change{Table: "trees", Op: history.Update, Old: tree("1", "oak"), New: tree("1", "birch")}) // 3
	write(30, "", history.Change{Table: "trees", Op: history.Truncate})                                                        // 4

	type answer struct {
		Seq    uint64
		Time   int64
		Newest bool
		Last   jsonRecord
		Tables map[string]struct{ Rows []map[string]string }
	}
	get := func(query string) (a answer) {
		t.Helper()
		res, err := http.Get(srv.URL + "/api/state" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	for _, c := range []struct {
		query, kind string
		seq         uint64
		time        int64
		newest      bool
	}{
		{"?at=10000", "oak", 2, 10000, false},
		{"?at=19999", "oak", 2, 10000, false},
		{"?at=29000", "birch", 3, 20000, false},
		{"?at=1", "", 1, 1000, false}, // before it all began
		{"?at=99000", "", 4, 30000, true},
		{"?seq=4&step=-1", "birch", 3, 20000, false},
		{"?seq=3&step=-1", "oak", 2, 10000, false},
		{"?seq=1&step=-1", "", 1, 1000, false},
		{"?seq=2&step=1", "birch", 3, 20000, false},
		{"?seq=3&step=1", "", 4, 30000, true},
		{"", "", 4, 30000, true},
	} {
		a := get(c.query)
		rows, kind := a.Tables["trees"].Rows, ""
		if len(rows) == 1 {
			kind = rows[0]["kind"]
		}
		if a.Seq != c.seq || a.Time != c.time || a.Newest != c.newest || kind != c.kind {
			t.Errorf("%q: record %d at %d, newest %v, %v", c.query, a.Seq, a.Time, a.Newest, rows)
		}
	}
	if a := get("?at=30000"); a.Last.Seq != 4 || a.Last.Text != "Emptied out 1 tree" {
		t.Errorf("last: %+v", a.Last)
	}
	for _, query := range []string{"?at=soon", "?seq=-4", "?seq=1&step=x"} {
		res, err := http.Get(srv.URL + "/api/state" + query)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s", query, res.Status)
		}
	}
	if store.Last() != 4 {
		t.Error("looking back was written down as history")
	}
	res, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	text, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(text), "undo_town_rewinds_total 11\n") {
		t.Errorf("rewinds aren't counted:\n%s", text)
	}
}

func TestTimelineRequest(t *testing.T) {
	store, srv := setup(t)
	now := time.Now()
	for i, label := range []string{"townsfolk", "", history.UndoLabel(3, false, "")} {
		store.Append(&history.Record{Kind: history.Txn, LSN: store.Last() + 1, Time: now.Add(time.Duration(i-3) * time.Second), Label: label, Changes: []history.Change{
			{Table: "trees", Op: history.Insert, New: history.Row{history.Text(fmt.Sprint(i)), history.Text("oak")}}}})
		if err := store.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) (a jsonTimeline) {
		t.Helper()
		res, err := http.Get(srv.URL + "/api/timeline" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := get("?span=60")
	if d := a.To - a.From; d != 60_000 || a.Step != 1000 || len(a.Bars) != 1 || a.Bars[0][1] != 1 {
		t.Errorf("%+v", a)
	}
	if len(a.Marks) != 2 || a.Marks[0].Kind != "hand" || a.Marks[0].Seq != 3 || a.Marks[1].Kind != "undo" {
		t.Errorf("marks %+v", a.Marks)
	}
	// Everything, from 1970 on. Nearly all of that is one long pause.
	if a = get(""); a.From != 1000 || a.Step != 1000 || len(a.Pauses) != 1 {
		t.Errorf("%+v", a)
	}
	// The moment in view stays on the timeline, also after it has slid out of the span.
	want := now.Add(-5 * time.Minute).UnixMilli()
	if a = get(fmt.Sprint("?span=60&keep=", want)); a.From != want {
		t.Errorf("from %d, want %d", a.From, want)
	}
}

// A list of what happened long ago must still know the names of buildings that are
// gone by now.
func TestOldEntriesKnowLostBuildings(t *testing.T) {
	store, err := history.Open(t.TempDir(), history.Options{})
	if err != nil {
		t.Fatal(err)
	}
	st := history.NewState("sys", []history.Table{
		{Name: "buildings", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "name"}}},
		{Name: "people", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "name"}, {Name: "home_id"}}}})
	st.Tables["buildings"].Rows["1:7"] = history.Row{history.Text("7"), history.Text("7 Acorn Street")}
	if err := store.Begin(st, "Recording started", false); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(store, recorder.New("", store, slog.Default()), "postgres://nobody@127.0.0.1:1/none", slog.Default()).Handler())
	t.Cleanup(func() { srv.Close(); store.Close() })
	person := func(home history.Value) history.Row { return history.Row{history.Text("1"), history.Text("Ada"), home} }
	for _, c := range []history.Change{
		{Table: "people", Op: history.Insert, New: person(history.Null)},
		{Table: "people", Op: history.Update, Old: person(history.Null), New: person(history.Text("7"))},
		{Table: "buildings", Op: history.Delete, Old: st.Tables["buildings"].Rows["1:7"]},
	} {
		store.Append(&history.Record{Kind: history.Txn, LSN: store.Last() + 1, Changes: []history.Change{c}})
		if err := store.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	res, err := http.Get(srv.URL + "/api/history?before=4")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var list []jsonRecord
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || !strings.Contains(list[0].Text, "7 Acorn Street") {
		t.Errorf("%+v", list[0].Text)
	}
	// Also when the building is already gone at the top of the list.
	res, err = http.Get(srv.URL + "/api/history")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	list = nil
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 || !strings.Contains(list[1].Text, "7 Acorn Street") {
		t.Errorf("%+v", list)
	}
}

func TestRowHistoryRequest(t *testing.T) {
	store, srv := setup(t)
	tree := func(id, kind string) history.Row { return history.Row{history.Text(id), history.Text(kind)} }
	write := func(label string, cs ...history.Change) {
		t.Helper()
		store.Append(&history.Record{Kind: history.Txn, LSN: store.Last() + 1, Time: time.Unix(int64(store.Last()*10), 0), Label: label, Changes: cs})
		if err := store.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	paint := func(id, from, to string) history.Change {
		return history.Change{Table: "trees", Op: history.Update, Old: tree(id, from), New: tree(id, to)}
	}
	write("townsfolk", history.Change{Table: "trees", Op: history.Insert, New: tree("1", "oak")})                   // 2
	write("", paint("1", "oak", "pine"), history.Change{Table: "trees", Op: history.Insert, New: tree("2", "oak")}) // 3
	write(history.RowUndoLabel(3, false, "x"), paint("1", "pine", "oak"))                                           // 4
	write(history.RestoreLabel(3, false, ""), paint("1", "oak", "pine"))                                            // 5

	get := func(query string) (a jsonRow, status int) {
		t.Helper()
		res, err := http.Get(srv.URL + "/api/row?" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		json.NewDecoder(res.Body).Decode(&a)
		return a, res.StatusCode
	}
	a, _ := get("table=trees&key=1")
	if len(a.Changes) != 4 || a.Next != "" {
		t.Fatalf("%+v", a)
	}
	restored, undone, painted, planted := a.Changes[0], a.Changes[1], a.Changes[2], a.Changes[3]
	if restored.Restores == nil || *restored.Restores != (jsonPast{Seq: 3, Time: 20_000}) || restored.Undoes != 0 {
		t.Errorf("%+v", restored)
	}
	if undone.Undoes != 3 || undone.Left != "x" || undone.Restores == nil || !undone.Restores.Row {
		t.Errorf("%+v", undone)
	}
	if painted.Others != 1 || *painted.Old["kind"] != "oak" || *painted.New["kind"] != "pine" || painted.Townsfolk || painted.Text != "Changed kind of tree 1 from oak to pine" {
		t.Errorf("%+v", painted)
	}
	if planted.Old != nil || !planted.Townsfolk || planted.Text != "Planted an oak tree" || planted.Key[0] != "1" {
		t.Errorf("%+v", planted)
	}
	// The whole record wasn't undone, only its part for this tree.
	if s := store.Last(); s != 5 {
		t.Errorf("%d records", s)
	}
	if undone, _ := store.Undone(3); undone {
		t.Error("record 3 counts as undone")
	}
	for i := range 70 {
		write("", paint("1", []string{"pine", "oak"}[i%2], []string{"oak", "pine"}[i%2]))
	}
	a, _ = get("table=trees&key=1")
	b, _ := get(a.Next)
	if len(a.Changes) != 60 || len(b.Changes) != 14 || b.Next != "" || b.Changes[0].Seq != a.Changes[59].Seq-1 {
		t.Errorf("%d and %d changes, next %q and %q", len(a.Changes), len(b.Changes), a.Next, b.Next)
	}
	if a, status := get("table=trees&key=99"); status != 200 || len(a.Changes) != 0 {
		t.Errorf("%d %+v", status, a)
	}
	for _, q := range []string{"", "table=stars&key=1", "table=trees", "table=trees&key=1&key=2"} {
		if _, status := get(q); status != http.StatusNotFound {
			t.Errorf("%q: %d", q, status)
		}
	}
	for path, want := range map[string]int{"/api/restore/x?table=trees": 400, "/api/restore/3": 409, "/api/undo/3?key=1": 400, "/api/restore/3?table=stars": 409} {
		if got := post(t, srv.URL+path); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
}
