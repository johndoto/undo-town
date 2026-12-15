package web

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSignalsKeepOnlyTheNewest(t *testing.T) {
	b := newSignals()
	list, n, wake := b.since(^uint64(0))
	if len(list) != 0 || n != 0 {
		t.Fatalf("a new stream starts with nothing: %v %d", list, n)
	}
	b.send(jsonSignal{Kind: "undo", Seq: 7})
	select {
	case <-wake:
	default:
		t.Fatal("a signal must wake the streams")
	}
	list, n, _ = b.since(n)
	if len(list) != 1 || list[0].Seq != 7 || n != 1 {
		t.Fatalf("%v %d", list, n)
	}
	for i := range keptSignals + 10 {
		b.send(jsonSignal{Kind: "rewind", Seq: uint64(100 + i)})
	}
	list, n, _ = b.since(n)
	if len(list) != keptSignals || list[0].Seq != 110 || list[len(list)-1].Seq != 100+keptSignals+9 || n != keptSignals+11 {
		t.Fatalf("a stream far behind gets the newest ones, in order: %d signals from %d, n=%d", len(list), list[0].Seq, n)
	}
}

// The architecture page follows from the newest record, and sees an undo leave
// before anything can come back from Postgres.
func TestTheDiagramHearsUndosOnTheirWay(t *testing.T) {
	store, srv := setup(t)
	plant(t, store, 3)
	next := listen(t, srv.URL+"/api/events?after=now&diagram=1")
	if e := next("stats"); !strings.Contains(e.data, `"watching":1`) {
		t.Fatalf("the stats should count this stream: %s", e.data)
	}
	// The database in setup can't be reached, so the undo fails, and says so.
	if got := post(t, srv.URL+"/api/undo/3", "Origin", srv.URL); got == http.StatusOK {
		t.Fatal("an undo without a database can't have worked")
	}
	var asked, done jsonSignal
	json.Unmarshal([]byte(next("signal").data), &asked)
	json.Unmarshal([]byte(next("signal").data), &done)
	if asked != (jsonSignal{Kind: "undo", Seq: 3}) {
		t.Errorf("first the request: %+v", asked)
	}
	if done.Kind != "undo" || done.Seq != 3 || !done.Done || done.Changed || done.Text == "" {
		t.Errorf("then how it went: %+v", done)
	}
	// after=now: what was there before isn't sent again.
	want := fmt.Sprint(store.Last() + 1)
	plant(t, store, 1)
	if e := next("record"); e.id != want {
		t.Fatalf("the diagram should start at the newest record: %+v", e)
	}
	// A rewind is a signal too.
	res, err := http.Get(srv.URL + "/api/state?seq=2&step=0")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var rewind jsonSignal
	json.Unmarshal([]byte(next("signal").data), &rewind)
	if rewind.Kind != "rewind" || rewind.Seq != 2 {
		t.Errorf("rewinding: %+v", rewind)
	}
}

// The town page doesn't ask for signals, and doesn't get them.
func TestTheTownPageGetsNoSignals(t *testing.T) {
	store, srv := setup(t)
	plant(t, store, 1)
	res, err := http.Get(srv.URL + "/api/events?after=2")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	post(t, srv.URL+"/api/undo/2", "Origin", srv.URL)
	plant(t, store, 1)
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if sc.Text() == "event: signal" {
			t.Fatal("the town page got a signal")
		}
		if sc.Text() == "event: record" {
			return // the signals would have come before it
		}
	}
	t.Fatal("no record came")
}

// Both pages link to each other, and the architecture page is there under both names.
func TestArchitecturePageIsLinkedBothWays(t *testing.T) {
	_, srv := setup(t)
	get := func(path string) string {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s", path, res.Status)
		}
		return string(body)
	}
	town := get("/")
	if !strings.Contains(town, `href="architecture"`) {
		t.Error("the town page has no link to the architecture page")
	}
	for _, path := range []string{"/architecture", "/architecture.html"} {
		page := get(path)
		if !strings.Contains(page, `href="./"`) {
			t.Errorf("%s has no link back to the town", path)
		}
		// The blocks, in order from the page to Postgres, and the townsfolk.
		at := 0
		for _, block := range []string{`id="b-page"`, `id="b-recorder"`, `id="b-stream"`, `id="b-history"`, `id="b-feed"`, `id="b-rewind"`, `id="b-undo"`, `id="b-postgres"`, `id="b-townsfolk"`} {
			i := strings.Index(page[at:], block)
			if i < 0 {
				t.Errorf("%s: %s is missing or out of order", path, block)
				continue
			}
			at += i
		}
	}
}
