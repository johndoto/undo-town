package undo

import (
	"reflect"
	"testing"

	"undo-town/internal/describe"
	"undo-town/internal/history"
)

var shape = history.Table{Name: "houses", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "roof"}, {Name: "walls"}}}

func row(v ...string) (r history.Row) {
	for _, s := range v {
		r = append(r, history.Text(s))
	}
	return r
}

func ins(v ...string) history.Change {
	return history.Change{Table: "houses", Op: history.Insert, New: row(v...)}
}
func del(v ...string) history.Change {
	return history.Change{Table: "houses", Op: history.Delete, Old: row(v...)}
}
func upd(old, new history.Row) history.Change {
	return history.Change{Table: "houses", Op: history.Update, Old: old, New: new}
}

func TestNetAddsUpWhatHappenedToEachRow(t *testing.T) {
	a, b, c := row("1", "red", "white"), row("1", "blue", "white"), row("1", "blue", "mint")
	moved := row("9", "red", "white")
	for name, tc := range map[string]struct {
		changes []history.Change
		want    []step
	}{
		"one delete":                  {[]history.Change{del("1", "red", "white")}, []step{{"houses", a, nil}}},
		"two updates become one":      {[]history.Change{upd(a, b), upd(b, c)}, []step{{"houses", a, c}}},
		"updated and then deleted":    {[]history.Change{upd(a, b), {Table: "houses", Op: history.Delete, Old: b}}, []step{{"houses", a, nil}}},
		"came and went":               {[]history.Change{ins("5", "red", "white"), del("5", "red", "white")}, nil},
		"built and then painted":      {[]history.Change{{Table: "houses", Op: history.Insert, New: a}, upd(a, b)}, []step{{"houses", nil, b}}},
		"replaced by another version": {[]history.Change{del("1", "red", "white"), {Table: "houses", Op: history.Insert, New: b}}, []step{{"houses", a, b}}},
		"changed there and back":      {[]history.Change{upd(a, b), upd(b, a)}, nil},
		"got another number":          {[]history.Change{upd(a, moved)}, []step{{"houses", a, moved}}},
		"number taken over": {[]history.Change{upd(a, moved), {Table: "houses", Op: history.Insert, New: b}},
			[]step{{"houses", a, moved}, {"houses", nil, b}}},
	} {
		got := net(&history.Record{Changes: tc.changes}, map[string]*history.Table{"houses": &shape})
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\ngot  %v\nwant %v", name, got, tc.want)
		}
	}
}

func TestExpandTruncateBringsBackTheRows(t *testing.T) {
	st := history.NewState("", []history.Table{shape})
	for _, r := range []history.Row{row("1", "red", "white"), row("2", "red", "white")} {
		st.Tables["houses"].Rows[shape.KeyOf(r)] = r
	}
	// One more arrives and one goes within the same transaction, before the truncate.
	r := &history.Record{Kind: history.Txn, Changes: []history.Change{ins("3", "pink", "white"), del("1", "red", "white"), {Table: "houses", Op: history.Truncate}, ins("4", "teal", "white")}}
	steps := net(expand(r, st), map[string]*history.Table{"houses": &shape})
	got := map[string]bool{}
	for _, s := range steps {
		if s.before != nil {
			got["-"+s.before[0].Text] = true
		}
		if s.after != nil {
			got["+"+s.after[0].Text] = true
		}
	}
	if want := map[string]bool{"-1": true, "-2": true, "+4": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDecide(t *testing.T) {
	red, pink, teal := row("1", "red", "white"), row("1", "pink", "white"), row("1", "teal", "white")
	for name, tc := range map[string]struct {
		step    step
		now     history.Row
		want    *history.Change
		reason  describe.Reason
		columns []string
	}{
		"deleted, still gone":                 {step{"houses", red, nil}, nil, &history.Change{Table: "houses", Op: history.Insert, New: red}, "", nil},
		"deleted, already back":               {step{"houses", red, nil}, red, nil, "", nil},
		"deleted, back but different":         {step{"houses", red, nil}, teal, nil, describe.Returned, nil},
		"added, untouched since":              {step{"houses", nil, red}, red, &history.Change{Table: "houses", Op: history.Delete, Old: red}, "", nil},
		"added, already gone":                 {step{"houses", nil, red}, nil, nil, "", nil},
		"added, changed since":                {step{"houses", nil, red}, teal, nil, describe.Changed, nil},
		"painted, untouched since":            {step{"houses", red, pink}, pink, &history.Change{Table: "houses", Op: history.Update, Old: pink, New: red}, "", nil},
		"painted, already back":               {step{"houses", red, pink}, red, nil, "", nil},
		"painted, painted again since":        {step{"houses", red, pink}, teal, nil, describe.Changed, []string{"roof"}},
		"painted, gone since":                 {step{"houses", red, pink}, nil, nil, describe.Gone, nil},
		"painted, other column changed since": {step{"houses", red, pink}, row("1", "pink", "mint"), &history.Change{Table: "houses", Op: history.Update, Old: row("1", "pink", "mint"), New: row("1", "red", "mint")}, "", nil},
		"two columns, one changed since": {step{"houses", red, row("1", "pink", "mint")}, row("1", "pink", "brick"),
			&history.Change{Table: "houses", Op: history.Update, Old: row("1", "pink", "brick"), New: row("1", "red", "brick")}, describe.Changed, []string{"walls"}},
	} {
		got, left := decide(tc.step, &shape, tc.now)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
		var reason describe.Reason
		var columns []string
		if left != nil {
			reason, columns = left.Reason, left.Columns
		}
		if reason != tc.reason || !reflect.DeepEqual(columns, tc.columns) {
			t.Errorf("%s: left %q %v, want %q %v", name, reason, columns, tc.reason, tc.columns)
		}
	}
}
