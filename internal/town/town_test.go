package town

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestMapMakesSense(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(Map), "\n")
	if len(lines) != 23 {
		t.Fatalf("%d lines", len(lines))
	}
	for i, l := range lines {
		if len(l) != 40 {
			t.Errorf("line %d is %d wide", i, len(l))
		}
	}
	if hall == (tile{}) || len(plots) <= firstHouses || len(meadow) <= firstTrees {
		t.Fatalf("hall %v, %d plots, %d meadow", hall, len(plots), len(meadow))
	}
	// Nothing may be built on top of something else.
	taken := map[tile]bool{}
	claim := func(x, y int) {
		if taken[tile{x, y}] {
			t.Errorf("tile %d,%d is used twice", x, y)
		}
		taken[tile{x, y}] = true
	}
	for _, p := range plots {
		claim(p.x, p.y)
		claim(p.x+1, p.y)
	}
	for x := range 4 {
		claim(hall.x+x, hall.y)
	}
	for _, r := range roads {
		claim(r.x, r.y)
	}
	for _, m := range meadow {
		claim(m.x, m.y)
	}
	names := map[string]bool{}
	for _, p := range plots {
		if names[address(p)] {
			t.Errorf("two houses are called %s", address(p))
		}
		names[address(p)] = true
	}
}

func TestBuildersWaitAfterADisaster(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	built := false
	for range 5000 {
		if choose(r, headcount{people: 60, homeless: 60}, true).name == "a house is built" {
			t.Fatal("building while in shock")
		}
		built = built || choose(r, headcount{people: 60, homeless: 60}, false).name == "a house is built"
	}
	if !built {
		t.Fatal("an empty town is never rebuilt")
	}
}

// Every disaster says how far it can reach, so the public demo can refuse one that
// would change too much before it strikes. The reach is only ever read, never
// written: it must be a plain SELECT.
func TestEveryDisasterCountsItsReach(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Disasters {
		if seen[d.ID] {
			t.Errorf("two disasters are called %q", d.ID)
		}
		seen[d.ID] = true
		if q := strings.TrimSpace(d.Reach); !strings.HasPrefix(q, "SELECT ") || strings.Contains(q, ";") {
			t.Errorf("%s: its reach should be one SELECT, not %q", d.ID, d.Reach)
		}
	}
}

func TestTooBigSaysSo(t *testing.T) {
	msg := TooBig{Rows: 5000, Max: 2000}.Error()
	if !strings.Contains(msg, "5000") || !strings.Contains(msg, "2000") {
		t.Errorf("%q", msg)
	}
}
