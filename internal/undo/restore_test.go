package undo

import (
	"reflect"
	"testing"

	"undo-town/internal/history"
)

func TestDifferencesLeadBackToThen(t *testing.T) {
	a, b, c, d := row("1", "red", "white"), row("2", "red", "white"), row("3", "red", "white"), row("4", "red", "white")
	b2 := row("2", "pink", "white")
	table := func(rows ...history.Row) map[string]history.Row {
		m := map[string]history.Row{}
		for _, r := range rows {
			m[shape.KeyOf(r)] = r
		}
		return m
	}
	got := differences("houses", table(a, b, c), table(a, b2, d))
	want := []history.Change{
		{Table: "houses", Op: history.Delete, Old: d}, // first, so that its plot is free
		{Table: "houses", Op: history.Update, Old: b2, New: b},
		{Table: "houses", Op: history.Insert, New: c},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if got := differences("houses", table(a, b), table(b, a)); got != nil {
		t.Errorf("nothing is different, but got %v", got)
	}
}

// Taking back a deleted house for one row brings along what went down with it, and
// nothing else.
func TestFamily(t *testing.T) {
	people := history.Table{Name: "people", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "home"}}}
	cats := history.Table{Name: "cats", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "owner"}}}
	j := &job{tables: map[string]*history.Table{"houses": &shape, "people": &people, "cats": &cats}, links: []link{
		{child: fullName("people"), parent: fullName("houses"), childCols: []string{"home"}, parentCols: []string{"id"}},
		{child: fullName("cats"), parent: fullName("people"), childCols: []string{"owner"}, parentCols: []string{"id"}}}}
	h := func(id string) history.Row { return row(id, "red", "white") }
	homeless := history.Row{history.Text("7"), history.Null}
	deleted := []step{
		{"cats", row("1", "8"), nil}, // goes with person 8, who went with house 1
		{"houses", h("1"), nil},
		{"houses", h("2"), nil},
		{"people", row("7", "1"), homeless},
		{"people", row("8", "1"), nil},
		{"people", row("9", "2"), nil},
		{"people", row("10", "1"), row("10", "1")},
	}
	var added []step
	for _, s := range deleted {
		added = append(added, step{s.table, s.after, s.before})
	}
	for name, steps := range map[string][]step{"deleted": deleted, "added": added} {
		if got, want := j.family(steps, "houses", h("1")), []step{steps[0], steps[1], steps[3], steps[4]}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %v\nwant %v", name, got, want)
		}
		// A person doesn't bring a house along.
		if got, want := j.family(steps, "people", row("9", "2")), []step{steps[5]}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s, one person: got %v, want %v", name, got, want)
		}
	}
	if got := j.family(deleted, "houses", h("5")); got != nil {
		t.Errorf("house 5 wasn't touched, but got %v", got)
	}
	// A row that got another number can be named by either.
	moved := []step{{"houses", h("1"), h("3")}}
	for _, id := range []string{"1", "3"} {
		if got := j.family(moved, "houses", h(id)); len(got) != 1 {
			t.Errorf("by number %s: %v", id, got)
		}
	}
}
