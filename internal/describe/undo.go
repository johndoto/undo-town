package describe

import (
	"fmt"
	"slices"
	"strings"

	"undo-town/internal/history"
)

// Reason says why an undo or restore left a row alone.
type Reason string

const (
	Changed     Reason = "changed"      // it was changed again since
	Gone        Reason = "gone"         // it was deleted since
	Returned    Reason = "returned"     // it's there again, but not as it was
	Taken       Reason = "taken"        // a newer row has something only one can have, such as its place on the map
	Orphan      Reason = "orphan"       // what it belongs to is gone
	InUse       Reason = "in use"       // newer rows belong to it
	Reshaped    Reason = "reshaped"     // the table isn't what it was
	NotRecorded Reason = "not recorded" // the recorder gave up on the table, so an undo would leave no trace
	Refused     Reason = "refused"      // some other rule in the database forbids it
)

// Left is a row, or some columns of it, that an undo didn't put back.
type Left struct {
	Table   string
	Row     history.Row
	Reason  Reason
	Columns []string // if it's only about these, the rest of the row was put back
	Detail  string   // Refused: what Postgres said
}

// Missing tells whether something is still missing after an undo. Where a newer
// change was kept nothing is: that is how it should be.
func Missing(left []Left) bool {
	return slices.ContainsFunc(left, func(l Left) bool { return l.Reason != Changed && l.Reason != Gone && l.Reason != Returned })
}

// undone describes a transaction that puts something back: an undo or a restore.
func undone(r *history.Record, l Lookup) string {
	same := ""
	if len(r.Changes) > 1 {
		same = sameUpdate(r, l)
	} else if r.Changes[0].Op == history.Update {
		same = one(&r.Changes[0], l)
	}
	if strings.HasPrefix(same, "Changed ") {
		return same
	} else if same != "" {
		return same + " again"
	}
	// Sort the changes into what came back, what was taken away and the rest.
	type pile struct {
		word    string
		changes []*history.Change
	}
	back, away, old := pile{word: "put back %s"}, pile{word: "took away %s"}, pile{word: "set %s back to how it was"}
	var rehomed, evicted, roofs, walls pile
	for i := range r.Changes {
		c := &r.Changes[i]
		cols := changed(c, l)
		only := ""
		if c.Op == history.Update && len(cols) == 1 {
			only = c.Table + "." + cols[0]
		}
		to := &old
		switch {
		case c.Op == history.Insert:
			to = &back
		case c.Op == history.Delete || c.Op == history.Truncate:
			to = &away
		case only == "people.home_id" && oldRow(c, l)["home_id"] == "":
			to = &rehomed
		case only == "people.home_id" && newRow(c, l)["home_id"] == "":
			to = &evicted
		case only == "buildings.roof":
			to = &roofs
		case only == "buildings.walls":
			to = &walls
		}
		to.changes = append(to.changes, c)
	}
	var parts []string
	if len(old.changes) > 1 {
		old.word = "set %s back to how they were"
	}
	for _, p := range []pile{back, away, old} {
		var names []string
		for _, c := range Counts(&history.Record{Changes: deref(p.changes)}) {
			names = append(names, amount(c.Table, c.N))
		}
		if len(p.changes) == 1 {
			row := p.changes[0].New
			if row == nil {
				row = p.changes[0].Old
			}
			names[0] = describeRow(p.changes[0], named(p.changes[0], row, l))
		}
		if c := p.changes; len(c) == 2 && c[0].Op != history.Update && c[0].Table == "buildings" && c[1].Table == "shops" {
			row := c[0].New
			if row == nil {
				row = c[0].Old
			}
			names = []string{describeRow(c[0], named(c[0], row, l)), "its shop"}
		}
		if len(names) > 0 {
			parts = append(parts, fmt.Sprintf(p.word, and(names)))
		}
	}
	if n := len(roofs.changes); n > 0 {
		parts = append(parts, fmt.Sprintf("gave %d %s the old colour back", n, plural(n, "roof", "roofs")))
	}
	if n := len(walls.changes); n > 0 {
		parts = append(parts, fmt.Sprintf("gave the walls of %s the old colour back", amount("buildings", n)))
	}
	if n := len(rehomed.changes); n > 0 {
		parts = append(parts, fmt.Sprintf("%s got their %s back", amount("people", n), plural(n, "home", "homes")))
	}
	if n := len(evicted.changes); n > 0 {
		parts = append(parts, fmt.Sprintf("%s lost their %s", amount("people", n), plural(n, "home", "homes")))
	}
	return capital(strings.Join(parts, ", "))
}

func deref(cs []*history.Change) []history.Change {
	out := make([]history.Change, len(cs))
	for i, c := range cs {
		out[i] = *c
	}
	return out
}

func plural(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// LeftAlone says what an undo left as it was and why, in a few plain sentences.
func LeftAlone(left []Left, l Lookup) string {
	type kind struct {
		table, columns, detail string
		reason                 Reason
	}
	var order []kind
	groups := map[kind][]Left{}
	for _, x := range left {
		k := kind{x.Table, strings.Join(x.Columns, ","), x.Detail, x.Reason}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], x)
	}
	var out []string
	for _, k := range order {
		g := groups[k]
		n := len(g)
		who := amount(k.table, n)
		if n == 1 {
			c := &history.Change{Table: k.table}
			if name := named(c, g[0].Row, l)["name"]; name != "" {
				who = short(name)
			}
		}
		out = append(out, capital(who)+" "+whyLeft(k.table, k.reason, g[0].Columns, k.detail, n)+".")
	}
	return strings.Join(out, " ")
}

func whyLeft(table string, why Reason, columns []string, detail string, n int) string {
	was, it, them, its, itIs := "were", "they", "them", "their", "they are"
	if n == 1 {
		was = "was"
		if table != "people" {
			it, them, its, itIs = "it", "it", "its", "it is"
		}
	}
	homes := table == "people" && len(columns) == 1 && columns[0] == "home_id"
	columns = slices.Clone(columns)
	for i, c := range columns {
		columns[i] = strings.ReplaceAll(strings.TrimSuffix(c, "_id"), "_", " ")
	}
	switch why {
	case Changed:
		if homes {
			return "kept the new " + plural(n, "home", "homes") + " they found since"
		}
		if len(columns) > 0 {
			return fmt.Sprintf("kept %s newer %s", its, and(columns))
		}
		return fmt.Sprintf("%s left alone because %s %s changed again since", was, it, plural(n, "was", "were"))
	case Gone:
		if table == "people" {
			return plural(n, "has", "have") + " left town since"
		}
		return fmt.Sprintf("%s left alone because %s gone by now", was, itIs)
	case Returned:
		return plural(n, "is", "are") + " back already, and changed since"
	case Taken:
		return fmt.Sprintf("couldn't come back because something newer has taken %s place", its)
	case Orphan:
		switch {
		case homes:
			return plural(n, "has", "have") + " no home to go back to"
		case len(columns) > 0:
			return fmt.Sprintf("couldn't get %s %s back because that is gone", its, and(columns))
		case table == "shops":
			return "couldn't come back because " + its + " " + plural(n, "building is", "buildings are") + " gone"
		}
		return fmt.Sprintf("couldn't come back because what %s belonged to is gone", it)
	case InUse:
		return fmt.Sprintf("%s left alone because something newer depends on %s", was, them)
	case Reshaped:
		return was + " left alone because the table was dropped, renamed or given other columns since"
	case NotRecorded:
		return was + " left alone because that table is no longer being recorded"
	}
	return fmt.Sprintf("%s left alone because the database refused: %s", was, short(detail))
}
