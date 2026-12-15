package web

import (
	"reflect"
	"testing"
	"time"

	"undo-town/internal/town"
)

func TestPausedStretchesForTheTimeline(t *testing.T) {
	at := func(s int) time.Time { return time.UnixMilli(int64(s) * 1000) }
	list := []town.Stretch{{From: at(10), To: at(20)}, {From: at(100), To: at(130)}, {From: at(200)}}
	if got := describeTownsfolk(list); got != (jsonTownsfolk{Paused: true, Since: 200_000}) {
		t.Errorf("going on: %+v", got)
	}
	if got := describeTownsfolk(list[:2]); got.Paused {
		t.Errorf("all ended, but %+v", got)
	}
	if got := describeTownsfolk(nil); got.Paused {
		t.Errorf("never paused, but %+v", got)
	}
	// Pauses that ended before the timeline begins are left out. One that goes on
	// has no end yet.
	want := [][]int64{{100_000, 130_000}, {200_000, 0}}
	if got := pausedStretches(list, at(120)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// A doze (nobody watching) has a third number, 1.
	list[1].Asleep = true
	want = [][]int64{{100_000, 130_000, 1}, {200_000, 0}}
	if got := pausedStretches(list, at(120)); !reflect.DeepEqual(got, want) {
		t.Errorf("with a doze: got %v, want %v", got, want)
	}
	list[2].Asleep = true
	if got := describeTownsfolk(list); got != (jsonTownsfolk{Paused: true, Since: 200_000, Asleep: true}) {
		t.Errorf("dozing: %+v", got)
	}
	if got := pausedStretches(nil, at(0)); got == nil || len(got) != 0 {
		t.Errorf("no pauses should be an empty list for JSON, got %#v", got)
	}
}
