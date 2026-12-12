package describe

import (
	"strings"
	"testing"

	"undo-town/internal/history"
)

func table(name string, cols ...string) *history.Table {
	t := &history.Table{Name: name, Key: []int{0}}
	for _, c := range cols {
		t.Columns = append(t.Columns, history.Column{Name: c})
	}
	return t
}

var lookup = Lookup{
	Table: func(n string) *history.Table {
		return map[string]*history.Table{
			"buildings": table("buildings", "id", "name", "kind", "roof", "floors"),
			"people":    table("people", "id", "name", "home_id", "mood"),
			"shops":     table("shops", "id", "name", "building_id", "is_open"),
			"trees":     table("trees", "id", "kind", "size"),
			"stars":     table("stars", "id", "shine"),
		}[n]
	},
	Building: func(id string) string { return map[string]string{"1": "3 Fern Road"}[id] },
}

func row(v ...string) (r history.Row) {
	for _, s := range v {
		if s == "-" {
			r = append(r, history.Null)
		} else {
			r = append(r, history.Text(s))
		}
	}
	return r
}

func ins(t string, v ...string) history.Change {
	return history.Change{Table: t, Op: history.Insert, New: row(v...)}
}
func del(t string, v ...string) history.Change {
	return history.Change{Table: t, Op: history.Delete, Old: row(v...)}
}
func upd(t string, old, new history.Row) history.Change {
	return history.Change{Table: t, Op: history.Update, Old: old, New: new}
}

func TestText(t *testing.T) {
	house := func(id, roof string) history.Row { return row(id, "3 Fern Road", "house", roof, "1") }
	ada := func(home, mood string) history.Row { return row("9", "Ada Moss", home, mood) }
	for want, changes := range map[string][]history.Change{
		"Tore down 3 Fern Road, 1 person lost their home":              {del("buildings", "1", "3 Fern Road", "house", "red", "1"), upd("people", ada("1", "sad"), ada("-", "sad"))},
		"Deleted 2 buildings, 2 people lost their homes":               {del("buildings", "1"), upd("people", ada("1", "sad"), ada("-", "sad")), del("buildings", "2"), upd("people", ada("2", "sad"), ada("-", "sad"))},
		"Tore down 3 Fern Road and its shop, 1 person lost their home": {del("buildings", "1", "3 Fern Road", "house", "red", "1"), del("shops", "1", "Hats"), upd("people", ada("1", "sad"), ada("-", "sad"))},
		"Tore down 3 Fern Road":                                        {del("buildings", "1", "3 Fern Road", "house", "red", "1")},
		"Painted the roof of 3 Fern Road blue":                         {upd("buildings", house("1", "red"), house("1", "blue"))},
		"Painted 2 roofs pink":                                         {upd("buildings", house("1", "red"), house("1", "pink")), upd("buildings", house("3", "pink"), house("3", "pink")), upd("buildings", house("2", "blue"), house("2", "pink"))},
		"Changed 2 buildings":                                          {upd("buildings", house("1", "red"), house("1", "pink")), upd("buildings", house("2", "blue"), house("2", "red"))},
		"Deleted 2 buildings and 1 shop, changed 1 person":             {del("buildings", "1"), upd("people", ada("1", "sad"), ada("1", "mad")), del("buildings", "2"), del("shops", "1")},
		"Built a new house at 3 Fern Road, and Ada Moss moved in":      {ins("buildings", "1", "3 Fern Road", "house", "red", "1"), ins("people", "9", "Ada Moss", "1", "proud")},
		"Emptied out 39 buildings and 1 person":                        {{Table: "buildings", Op: history.Truncate, Removed: 39}, {Table: "people", Op: history.Truncate, Removed: 1}, {Table: "shops", Op: history.Truncate}},
		"Emptied out 0 rows in stars":                                  {{Table: "stars", Op: history.Truncate}},
		"Ada Moss lost their home":                                     {upd("people", ada("1", "happy"), ada("-", "happy"))},
		"Ada Moss found a home at 3 Fern Road":                         {upd("people", ada("-", "sad"), ada("1", "happy"))},
		"Ada Moss moved to building 7":                                 {upd("people", ada("1", "sad"), ada("7", "sad"))},
		"Ada Moss moved into town, without a home":                     {ins("people", "9", "Ada Moss", "-", "sad")},
		"Saved Ada Moss again, with no difference":                     {upd("people", ada("1", "sad"), ada("1", "sad"))},
		"Saved 2 buildings and 1 person again, with no difference":     {upd("buildings", house("1", "pink"), house("1", "pink")), upd("people", ada("1", "sad"), ada("1", "sad")), upd("buildings", house("2", "pink"), house("2", "pink"))},
		"Painted the roof of 3 Fern Road pink":                         {upd("buildings", house("1", "pink"), house("1", "pink")), upd("buildings", house("2", "red"), house("2", "pink"))},
		"Deleted 1 tree, added 1 tree, and all is as it was":           {del("trees", "1", "oak", "1"), ins("trees", "1", "oak", "1")},
		"Planted an oak tree":                                          {ins("trees", "1", "oak", "1")},
		"Planted a money tree":                                         {ins("trees", "1", "money tree", "1")},
		"A pine tree grew":                                             {upd("trees", row("1", "pine", "1"), row("1", "pine", "2"))},
		"Added 1 row in stars":                                         {ins("stars", "1", "lots")},
		"Changed shine of a row in stars from lots to nothing":         {upd("stars", row("1", "lots"), row("1", "-"))},
		"Deleted 1 row in unheard_of":                                  {del("unheard_of", "1")},
	} {
		if got := Text(&history.Record{Kind: history.Txn, Changes: changes}, lookup); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

func TestLongValuesAreCut(t *testing.T) {
	got := Text(&history.Record{Kind: history.Txn, Changes: []history.Change{del("people", "1", strings.Repeat("é", 500), "-", "-")}}, lookup)
	if len([]rune(got)) > 80 {
		t.Fatalf("%d characters", len([]rune(got)))
	}
}

func TestCounts(t *testing.T) {
	got := Counts(&history.Record{Changes: []history.Change{del("shops", "1"), del("shops", "2"), {Table: "trees", Op: history.Truncate, Removed: 80}}})
	if len(got) != 2 || got[0] != (Count{"shops", "delete", 2}) || got[1] != (Count{"trees", "truncate", 80}) {
		t.Fatalf("%+v", got)
	}
}
