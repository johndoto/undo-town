package town

import (
	"math/rand/v2"
	"strconv"
)

var (
	firstNames = []string{"Ada", "Bram", "Clio", "Dot", "Edda", "Finn", "Greta", "Hugo", "Ines", "Jory", "Kit", "Lotte",
		"Mabel", "Nils", "Olive", "Pip", "Quill", "Rosa", "Sunny", "Tove", "Uma", "Viggo", "Wren", "Yara", "Zeke",
		"Basil", "Cora", "Elio", "Fern", "Gus", "Hazel", "Juno", "Leif", "Maud", "Otto", "Poppy", "Rufus", "Saskia", "Toby", "Willa"}
	lastNames = []string{"Appleby", "Birch", "Crumb", "Dale", "Elder", "Finch", "Goose", "Hill", "Ivy", "Juniper", "Kettle",
		"Larch", "Moss", "Nettle", "Oakes", "Pebble", "Quince", "Reed", "Sparrow", "Thistle", "Underhill", "Vale", "Wick", "Yarrow"}

	roofs  = []string{"red", "orange", "plum", "teal", "blue", "green", "brown", "pink"}
	walls  = []string{"cream", "white", "peach", "mint", "sky", "butter", "brick", "lilac"}
	shirts = []string{"red", "blue", "green", "yellow", "purple", "orange", "white", "teal"}
	hairs  = []string{"black", "brown", "ginger", "blonde", "grey", "white"}
	moods  = []string{"happy", "sleepy", "hungry", "singing", "in love", "grumpy", "curious", "proud"}
	woods  = []string{"oak", "pine", "birch", "cherry", "apple"}

	trades = []struct {
		name, title string
		specials    []string
	}{
		{"bakery", "Bakery", []string{"plum tart", "cinnamon buns", "seeded rye", "honey cake", "cheese twists"}},
		{"books", "Books", []string{"sea stories", "a map of the stars", "ghost tales", "the big book of moss"}},
		{"flowers", "Flowers", []string{"tulips", "sunflowers", "wild roses", "a very large fern"}},
		{"cheese", "Cheese", []string{"smoked gouda", "blue cheese", "goat cheese with herbs"}},
		{"tea", "Tea Room", []string{"mint tea", "apple tea", "ginger and lemon", "tea with a biscuit"}},
		{"toys", "Toys", []string{"wooden ducks", "kites", "tiny trains", "spinning tops"}},
		{"hats", "Hats", []string{"straw hats", "hats with feathers", "one enormous hat"}},
		{"soup", "Soup", []string{"pumpkin soup", "tomato soup", "leek and potato", "soup of the day before"}},
	}
)

func pick[T any](r *rand.Rand, from []T) T { return from[r.IntN(len(from))] }

// other picks something different from what it is now.
func other(r *rand.Rand, from []string, not string) string {
	for {
		if s := pick(r, from); s != not {
			return s
		}
	}
}

func personName(r *rand.Rand) string { return pick(r, firstNames) + " " + pick(r, lastNames) }

func itoa(n int) string { return strconv.Itoa(n) }
