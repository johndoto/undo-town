package web

import "sync"

// Signals tell the architecture page about requests to the recorder that aren't
// records: an undo or a restore being asked for and how it went, and a past moment
// being rebuilt for the slider. Records say what reached Postgres. Signals say
// what was on its way there, so the diagram can show an undo leaving the page
// before its record comes back through the change feed.
//
// They are kept in memory only, and only the newest few. A stream that falls
// behind misses some, which costs a dot in the diagram and nothing else.

type jsonSignal struct {
	Kind    string `json:"kind"`              // "undo", "restore" or "rewind"
	Seq     uint64 `json:"seq,omitempty"`     // the record it is about
	Done    bool   `json:"done,omitempty"`    // the request is over
	Changed bool   `json:"changed,omitempty"` // and something was put back
	Text    string `json:"text,omitempty"`    // how it went, in words
}

const keptSignals = 64

type signals struct {
	mu   sync.Mutex
	sent uint64 // how many there have ever been
	last [keptSignals]jsonSignal
	wake chan struct{} // closed at the next signal
}

func newSignals() *signals { return &signals{wake: make(chan struct{})} }

func (b *signals) send(s jsonSignal) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last[b.sent%keptSignals] = s
	b.sent++
	close(b.wake)
	b.wake = make(chan struct{})
}

// since returns the signals that came after the first n that are still kept, the
// n to ask with next time, and a channel that closes when there is another one.
func (b *signals) since(n uint64) ([]jsonSignal, uint64, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	from := max(n, b.sent-min(b.sent, keptSignals))
	var out []jsonSignal
	for i := from; i < b.sent; i++ {
		out = append(out, b.last[i%keptSignals])
	}
	return out, b.sent, b.wake
}
