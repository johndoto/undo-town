package describe

import (
	"testing"

	"undo-town/internal/history"
)

func TestUndoText(t *testing.T) {
	house := func(id, roof string) history.Row { return row(id, "3 Fern Road", "house", roof, "1") }
	ada := func(home, mood string) history.Row { return row("9", "Ada Moss", home, mood) }
	put := func(r history.Row) history.Change {
		return history.Change{Table: "buildings", Op: history.Insert, New: r}
	}
	for want, changes := range map[string][]history.Change{
		"Put back 2 buildings and 1 shop, 2 people got their homes back": {put(house("1", "red")), put(house("2", "red")), ins("shops", "1", "Dot's Hats"), upd("people", ada("-", "sad"), ada("1", "sad")), upd("people", ada("-", "sad"), ada("2", "sad"))},
		"Put back 3 Fern Road, 1 person got their home back":             {put(house("1", "red")), upd("people", ada("-", "sad"), ada("1", "sad"))},
		"Put back 3 Fern Road":                            {put(house("1", "red"))},
		"Put back 3 Fern Road and its shop":               {put(house("1", "red")), ins("shops", "1", "Hats")},
		"Put back tree 4":                                 {ins("trees", "4", "oak", "1")},
		"Took away 3 Fern Road, 1 person lost their home": {del("buildings", "1", "3 Fern Road", "house", "red", "1"), upd("people", ada("1", "sad"), ada("-", "sad"))},
		"Gave 2 roofs the old colour back":                {upd("buildings", house("1", "pink"), house("1", "red")), upd("buildings", house("2", "pink"), house("2", "blue"))},
		"Painted 2 roofs pink again":                      {upd("buildings", house("1", "red"), house("1", "pink")), upd("buildings", house("2", "blue"), house("2", "pink"))},
		"Painted the roof of 3 Fern Road red again":       {upd("buildings", house("1", "pink"), house("1", "red"))},
		"Ada Moss is happy again":                         {upd("people", ada("1", "sad"), ada("1", "happy"))},
		"Changed size of tree 1 from 2 to 1":              {upd("trees", row("1", "pine", "2"), row("1", "pine", "1"))},
		"Put back 2 rows in stars":                        {ins("stars", "1", "lots"), ins("stars", "2", "lots")},
		"Set 2 people back to how they were":              {upd("people", ada("1", "sad"), ada("2", "mad")), upd("people", ada("1", "sad"), ada("1", "mad"))},
	} {
		r := &history.Record{Seq: 9, Kind: history.Txn, Label: history.UndoLabel(5, false, "x"), Changes: changes}
		if got := Text(r, lookup); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

func TestLeftAlone(t *testing.T) {
	ada, house := row("9", "Ada Moss", "1", "sad"), row("1", "3 Fern Road", "house", "red", "1")
	home := []string{"home_id"}
	for want, left := range map[string][]Left{
		"": nil,
		"Ada Moss kept the new home they found since.":                                                                     {{Table: "people", Row: ada, Reason: Changed, Columns: home}},
		"2 people kept the new homes they found since.":                                                                    {{Table: "people", Row: ada, Reason: Changed, Columns: home}, {Table: "people", Row: ada, Reason: Changed, Columns: home}},
		"3 Fern Road kept its newer roof and floors.":                                                                      {{Table: "buildings", Row: house, Reason: Changed, Columns: []string{"roof", "floors"}}},
		"3 Fern Road was left alone because it was changed again since.":                                                   {{Table: "buildings", Row: house, Reason: Changed}},
		"3 Fern Road is back already, and changed since.":                                                                  {{Table: "buildings", Row: house, Reason: Returned}},
		"Ada Moss has left town since.":                                                                                    {{Table: "people", Row: ada, Reason: Gone}},
		"3 Fern Road couldn't come back because something newer has taken its place. 2 people have no home to go back to.": {{Table: "buildings", Row: house, Reason: Taken}, {Table: "people", Row: ada, Reason: Orphan, Columns: home}, {Table: "people", Row: ada, Reason: Orphan, Columns: home}},
		"1 shop couldn't come back because its building is gone.":                                                          {{Table: "shops", Row: row("1"), Reason: Orphan}},
		"3 Fern Road was left alone because something newer depends on it.":                                                {{Table: "buildings", Row: house, Reason: InUse}},
		"2 rows in stars were left alone because that table is no longer being recorded.":                                  {{Table: "stars", Reason: NotRecorded}, {Table: "stars", Reason: NotRecorded}},
		"1 row in stars was left alone because the database refused: too shiny.":                                           {{Table: "stars", Reason: Refused, Detail: "too shiny"}},
	} {
		if got := LeftAlone(left, lookup); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
	if home[0] != "home_id" {
		t.Error("the caller's columns were changed")
	}
}
