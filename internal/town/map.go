// Package town makes the little town that Undo Town watches: its tables, its
// first inhabitants, and the steady stream of small events that keeps it alive.
// The recorder knows nothing about this package. It would record any tables.
package town

import (
	_ "embed"
	"strings"
)

// Map is a drawing of the land, one character per tile. The page uses the same
// file for the water, the lamps and the fountain. Everything else on the page
// comes from the database.
//
//	.  grass      +  path    #  bridge   o  town square
//	~  water      L  lamp    F  fountain
//	H  a place for a house, two tiles wide    T  the town hall, four tiles wide
//
//go:embed town.map
var Map string

type tile struct{ x, y int }

type road struct {
	tile
	surface string
}

var (
	plots  []tile // where a house can stand
	hall   tile
	roads  []road
	meadow []tile // where a tree can stand
)

func init() {
	for y, line := range strings.Split(strings.TrimSpace(Map), "\n") {
		for x, c := range strings.TrimSpace(line) {
			t := tile{x, y}
			switch c {
			case 'H':
				plots = append(plots, t)
			case 'T':
				hall = t
			case '+':
				roads = append(roads, road{t, "path"})
			case '#':
				roads = append(roads, road{t, "bridge"})
			case 'o', 'F':
				roads = append(roads, road{t, "square"})
			case '.':
				meadow = append(meadow, t)
			}
		}
	}
}

// address names a plot after its street and its place along it.
func address(p tile) string {
	street := "Fern Road"
	switch {
	case p.y < 6:
		street = "Willow Lane"
	case p.y < 12:
		street = "Acorn Street"
	case p.y < 17:
		street = "Kettle Row"
	}
	return itoa(p.x+1) + " " + street
}
