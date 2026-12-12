// Package describe puts a transaction into a short, plain sentence, such as
// "Deleted 39 buildings and 10 shops". It knows the town's tables by name and
// falls back to "rows in foo" for any other table.
package describe

import (
	"fmt"
	"slices"
	"strings"

	"undo-town/internal/history"
)

// Count is how many rows of one table a transaction touched in one way.
type Count struct {
	Table string `json:"table"`
	Op    string `json:"op"`
	N     int    `json:"n"`
}

// Lookup helps to name things. Both functions may be nil.
type Lookup struct {
	// Table returns the shape of a table at the time of the transaction.
	Table func(name string) *history.Table
	// Building returns the name of a building by id, or "".
	Building func(id string) string
}

// Counts adds up what a transaction did, in the order it first did each thing.
func Counts(r *history.Record) []Count {
	var out []Count
	at := map[[2]string]int{}
	for i := range r.Changes {
		c := &r.Changes[i]
		n := 1
		if c.Op == history.Truncate {
			n = c.Removed
		}
		k := [2]string{c.Table, c.Op.String()}
		j, ok := at[k]
		if !ok {
			j = len(out)
			at[k] = j
			out = append(out, Count{Table: c.Table, Op: k[1]})
		}
		out[j].N += n
	}
	return out
}

var nouns = map[string][2]string{
	"buildings": {"building", "buildings"},
	"people":    {"person", "people"},
	"shops":     {"shop", "shops"},
	"trees":     {"tree", "trees"},
	"roads":     {"road tile", "road tiles"},
}

func noun(table string, n int) string {
	w, ok := nouns[table]
	if !ok {
		w = [2]string{"row in " + table, "rows in " + table}
	}
	if n == 1 {
		return w[0]
	}
	return w[1]
}

func amount(table string, n int) string { return fmt.Sprintf("%d %s", n, noun(table, n)) }

// Text describes any record.
func Text(r *history.Record, l Lookup) string {
	switch r.Kind {
	case history.Start:
		return r.Note
	case history.Stopped:
		return fmt.Sprintf("No longer recording %s: %s", r.Table, r.Note)
	case history.Txn:
		same := func(c history.Change) bool { return c.Same() }
		if slices.ContainsFunc(r.Changes, same) {
			// Rows that were written again without a difference don't count.
			real := *r
			real.Changes = slices.DeleteFunc(slices.Clone(r.Changes), same)
			if len(real.Changes) == 0 {
				return savedAgain(r, l)
			}
			r = &real
		}
		if of, _, _ := r.Undoes(); of > 0 && len(r.Changes) > 0 {
			return undone(r, l)
		}
		if len(r.Changes) == 1 || isMoveIn(r) {
			if s := one(&r.Changes[0], l); s != "" {
				if len(r.Changes) > 1 {
					if who := newRow(&r.Changes[1], l); who["name"] != "" {
						s += ", and " + who["name"] + " moved in"
					}
				}
				return s
			}
		}
		if s := sameUpdate(r, l); s != "" {
			return s
		}
		if r.Rows() > 0 && r.Same() { // such as deleting rows and adding them again
			return tally(r, l) + ", and all is as it was"
		}
		return tally(r, l)
	}
	return ""
}

// savedAgain describes updates that made no difference at all.
func savedAgain(r *history.Record, l Lookup) string {
	if len(r.Changes) == 1 {
		return one(&r.Changes[0], l)
	}
	var what []string
	for _, c := range Counts(r) {
		what = append(what, amount(c.Table, c.N))
	}
	return "Saved " + and(what) + " again, with no difference"
}

// evictions counts people who lost their home, if that is all that happened to
// people in this transaction. It happens by itself when a building is deleted.
func evictions(r *history.Record, l Lookup) int {
	n := 0
	for i := range r.Changes {
		c := &r.Changes[i]
		if c.Table != "people" {
			continue
		}
		cols := changed(c, l)
		if c.Op != history.Update || len(cols) != 1 || cols[0] != "home_id" || newRow(c, l)["home_id"] != "" {
			return 0
		}
		n++
	}
	return n
}

// isMoveIn recognises a new building with its first inhabitant.
func isMoveIn(r *history.Record) bool {
	c := r.Changes
	return len(c) == 2 && c[0].Op == history.Insert && c[0].Table == "buildings" && c[1].Op == history.Insert && c[1].Table == "people"
}

// tally groups the counts by what was done: "Deleted 39 buildings and 10 shops, changed 64 people".
func tally(r *history.Record, l Lookup) string {
	counts := Counts(r)
	evicted := evictions(r, l)
	var some []Count // emptying an already empty table isn't worth a mention
	for _, c := range counts {
		if c.N > 0 {
			some = append(some, c)
		}
	}
	if len(some) > 0 {
		counts = some
	}
	verbs := []struct{ op, word string }{{"truncate", "emptied out"}, {"delete", "deleted"}, {"insert", "added"}, {"update", "changed"}}
	var parts []string
	for _, v := range verbs {
		var what []string
		for _, c := range counts {
			if c.Op == v.op && !(evicted > 0 && c.Table == "people") {
				what = append(what, amount(c.Table, c.N))
			}
		}
		if len(what) > 0 {
			parts = append(parts, v.word+" "+and(what))
		}
	}
	if c := &r.Changes[0]; len(parts) == 1 && c.Op == history.Delete && c.Table == "buildings" && counts[0].N == 1 {
		// A single building has a name.
		rest := slices.DeleteFunc(slices.Clone(counts[1:]), func(c Count) bool { return c.Table == "people" && evicted > 0 })
		if len(rest) == 0 {
			parts[0] = one(c, l)
		} else if len(rest) == 1 && rest[0] == (Count{"shops", "delete", 1}) {
			parts[0] = one(c, l) + " and its shop"
		}
	}
	switch {
	case evicted == 1:
		parts = append(parts, "1 person lost their home")
	case evicted > 1:
		parts = append(parts, fmt.Sprintf("%d people lost their homes", evicted))
	}
	s := strings.Join(parts, ", ")
	if s == "" {
		return "Nothing"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func and(s []string) string {
	if len(s) == 1 {
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// sameUpdate describes an update that gave many rows of one table the same value.
func sameUpdate(r *history.Record, l Lookup) string {
	table, col, to := r.Changes[0].Table, "", ""
	for i := range r.Changes {
		c := &r.Changes[i]
		if c.Op != history.Update || c.Table != table {
			return ""
		}
		cols := changed(c, l)
		if len(cols) != 1 || col != "" && (cols[0] != col || newRow(c, l)[col] != to) {
			return ""
		}
		col = cols[0]
		to = newRow(c, l)[col]
	}
	n := len(r.Changes)
	switch {
	case col == "" || to == "":
		return ""
	case table == "buildings" && col == "roof":
		return fmt.Sprintf("Painted %d roofs %s", n, short(to))
	case table == "buildings" && col == "walls":
		return fmt.Sprintf("Painted the walls of %d buildings %s", n, short(to))
	}
	return fmt.Sprintf("Set %s to %s for %s", col, short(to), amount(table, n))
}

func named(c *history.Change, row history.Row, l Lookup) map[string]string {
	out := map[string]string{}
	if l.Table == nil {
		return out
	}
	t := l.Table(c.Table)
	if t == nil {
		return out
	}
	for i, v := range row {
		if i < len(t.Columns) && !v.Null {
			out[t.Columns[i].Name] = v.Text
		}
	}
	return out
}

func newRow(c *history.Change, l Lookup) map[string]string { return named(c, c.New, l) }
func oldRow(c *history.Change, l Lookup) map[string]string { return named(c, c.Old, l) }

// changed lists the columns an update really changed.
func changed(c *history.Change, l Lookup) []string {
	if l.Table == nil {
		return nil
	}
	t := l.Table(c.Table)
	if t == nil {
		return nil
	}
	var out []string
	for i := range c.New {
		if i < len(c.Old) && i < len(t.Columns) && c.New[i] != c.Old[i] {
			out = append(out, t.Columns[i].Name)
		}
	}
	return out
}

// short keeps a value typed by somebody in psql from filling the page.
func short(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:57]) + "..."
	}
	return s
}

// one describes a change to a single row in the words of the town. It returns ""
// if it has nothing better to say than a count.
func one(c *history.Change, l Lookup) string {
	now, was := newRow(c, l), oldRow(c, l)
	get := func(m map[string]string, col, otherwise string) string {
		if m[col] == "" {
			return otherwise
		}
		return short(m[col])
	}
	building := func(id, otherwise string) string {
		if id == "" {
			return otherwise
		}
		if l.Building != nil {
			if n := l.Building(id); n != "" {
				return short(n)
			}
		}
		return "building " + id
	}
	if c.Op == history.Truncate {
		return ""
	}
	only := ""
	if c.Op == history.Update {
		cols := changed(c, l)
		if len(cols) == 0 {
			return "Saved " + describeRow(c, now) + " again, with no difference"
		}
		// Moving in and cheering up at once is still moving.
		only = cols[0]
		if len(cols) > 1 && !(c.Table == "people" && cols[0] == "home_id") {
			return fmt.Sprintf("Changed %s of %s", and(cols), describeRow(c, was))
		}
	}

	switch c.Table {
	case "buildings":
		name := get(was, "name", get(now, "name", "a building"))
		switch {
		case c.Op == history.Insert:
			return fmt.Sprintf("Built a new %s at %s", get(now, "kind", "building"), name)
		case c.Op == history.Delete:
			return "Tore down " + name
		case only == "roof":
			return fmt.Sprintf("Painted the roof of %s %s", name, get(now, "roof", "nothing at all"))
		case only == "walls":
			return fmt.Sprintf("Painted the walls of %s %s", name, get(now, "walls", "nothing at all"))
		case only == "floors" && now["floors"] > was["floors"]:
			return name + " got another floor"
		case only == "name":
			return fmt.Sprintf("Renamed %s to %s", name, get(now, "name", "nothing"))
		}
	case "people":
		name := get(was, "name", get(now, "name", "Someone"))
		switch {
		case c.Op == history.Insert:
			return fmt.Sprintf("%s moved into %s", name, building(now["home_id"], "town, without a home"))
		case c.Op == history.Delete:
			return name + " left town"
		case only == "home_id" && now["home_id"] == "":
			return name + " lost their home"
		case only == "home_id" && was["home_id"] == "":
			return fmt.Sprintf("%s found a home at %s", name, building(now["home_id"], ""))
		case only == "home_id":
			return fmt.Sprintf("%s moved to %s", name, building(now["home_id"], ""))
		case only == "mood":
			return fmt.Sprintf("%s is %s", name, get(now, "mood", "feeling nothing"))
		case only == "name":
			return fmt.Sprintf("%s is now called %s", name, get(now, "name", "nothing"))
		}
	case "shops":
		name := get(was, "name", get(now, "name", "A shop"))
		switch {
		case c.Op == history.Insert:
			return fmt.Sprintf("%s opened at %s", name, building(now["building_id"], "an unknown address"))
		case c.Op == history.Delete:
			return name + " shut for good"
		case only == "is_open" && now["is_open"] == "t":
			return name + " opened its doors"
		case only == "is_open":
			return name + " closed for now"
		case only == "special":
			return fmt.Sprintf("%s has %s today", name, get(now, "special", "nothing"))
		}
	case "trees":
		kind := get(was, "kind", get(now, "kind", "tree"))
		tree := article(kind)
		if !strings.HasSuffix(kind, "tree") {
			tree += " tree"
		}
		switch {
		case c.Op == history.Insert:
			return "Planted " + tree
		case c.Op == history.Delete:
			return "Cut down " + tree
		case only == "size" && now["size"] > was["size"]:
			return strings.ToUpper(tree[:1]) + tree[1:] + " grew"
		}
	}
	if c.Op == history.Update {
		return fmt.Sprintf("Changed %s of %s from %s to %s", only, describeRow(c, was), get(was, only, "nothing"), get(now, only, "nothing"))
	}
	return ""
}

func article(s string) string {
	if strings.ContainsRune("aeiou", rune(s[0])) {
		return "an " + s
	}
	return "a " + s
}

// describeRow names one row as well as it can.
func describeRow(c *history.Change, row map[string]string) string {
	if row["name"] != "" {
		return short(row["name"])
	}
	if w, ok := nouns[c.Table]; ok {
		if row["id"] != "" {
			return w[0] + " " + row["id"]
		}
		return "a " + w[0]
	}
	return "a row in " + c.Table
}
