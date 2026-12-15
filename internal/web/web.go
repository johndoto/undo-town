// Package web serves the page, a live stream of what gets recorded, and metrics.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"undo-town/internal/basepath"
	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
	"undo-town/internal/undo"
)

//go:embed static
var static embed.FS

// Server answers the page's requests. Everything it shows comes from the history
// store, so if the page shows a change, that change is on disk.
type Server struct {
	store *history.Store
	rec   *recorder.Recorder
	log   *slog.Logger
	url   string // the live database, for undo and for disasters
	undo  *undo.Undoer
	folk  *townsfolk // the pause button
	// sleep lets the townsfolk doze while nobody watches (see idle.go), and
	// idleLook is how often that is looked at. Fields, so tests can pretend.
	sleep    sleeper
	idleLook time.Duration
	// status is how the recorder is doing, for /healthz. A field, so tests can
	// pretend.
	status func() recorder.Status
	// strikeWith runs a disaster, changing at most maxRows rows (0: no cap). A
	// field, so tests can pretend.
	strikeWith func(ctx context.Context, id string, maxRows int64) (int64, error)

	// PSQLHint is the command the page offers for typing SQL by hand.
	PSQLHint string
	// Base is the path the town lives under, such as /undo-town/ (see
	// internal/basepath). Empty or "/": at the root.
	Base string

	public  Public   // see public.go. Off unless GoPublic was called.
	limiter *limiter // for public mode's rate limits

	signals  *signals     // requests on their way, for the architecture page
	watching atomic.Int64 // live streams open right now

	rewinding  sync.Mutex // one at a time, because each builds a copy of every table
	rewinds    atomic.Int64
	lastRewind atomic.Int64 // how long it took, in nanoseconds
}

func New(store *history.Store, rec *recorder.Recorder, databaseURL string, log *slog.Logger) *Server {
	s := &Server{store: store, rec: rec, log: log, url: databaseURL, undo: undo.New(databaseURL, store), folk: newTownsfolk(databaseURL), signals: newSignals(), status: rec.Status, PSQLHint: "docker compose exec db psql -U town town"}
	s.strikeWith = s.strikeInDatabase
	s.sleep, s.idleLook = s.folk, time.Second
	return s
}

// GoPublic switches public mode on (see public.go), if p.On. Call it before
// Handler.
func (s *Server) GoPublic(p Public) {
	if !p.On {
		return
	}
	s.public = p
	s.limiter = newLimiter(p.PerClient, p.Overall)
	s.undo.MaxRows = p.MaxRows
	s.PSQLHint = "" // nobody outside can reach psql
}

type route struct {
	pattern string
	handler http.HandlerFunc
}

// routes lists everything the page may ask for. The POSTs are the only requests
// that change the database, and none of them takes SQL: see TestPostsTakeNoSQL.
func (s *Server) routes(files fs.FS) []route {
	return []route{
		{"GET /", http.FileServerFS(files).ServeHTTP},
		// How it all fits together, with the town's real changes travelling the diagram.
		{"GET /architecture", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "architecture.html") }},
		{"GET /town.map", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, town.Map)
		}},
		{"GET /api/state", s.state},
		{"GET /api/timeline", s.timeline},
		{"GET /api/history", s.history},
		{"GET /api/events", s.events},
		{"GET /api/about", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, map[string]any{"psql": s.PSQLHint, "public": s.public.On})
		}},
		{"GET /api/disasters", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, town.Disasters) }},
		{"POST /api/disasters/{id}", s.strike},
		{"GET /api/row", s.row},
		{"POST /api/undo/{seq}", s.takeBack},
		{"POST /api/restore/{seq}", s.restore},
		{"GET /api/townsfolk", s.townsfolkState},
		{"POST /api/townsfolk/pause", s.pauseTownsfolk(true)},
		{"POST /api/townsfolk/resume", s.pauseTownsfolk(false)},
	}
}

// under serves h under s.Base. Outside it, even /healthz and /metrics are 404s.
func (s *Server) under(h http.Handler) http.Handler {
	if s.Base == "" {
		return h
	}
	return basepath.Under(s.Base, h)
}

func (s *Server) Handler() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err)
	}
	page := http.NewServeMux()
	for _, r := range s.routes(files) {
		page.HandleFunc(r.pattern, r.handler)
	}

	mux := http.NewServeMux()
	// For a supervisor or Docker: 200 only while the change feed is being followed.
	mux.HandleFunc("GET /healthz", s.health)
	// There are no logins, so any page on the web could try to send a visitor's
	// browser here. Requests that change something must come from our own page.
	guarded := http.NewCrossOriginProtection().Handler
	if !s.public.On {
		mux.HandleFunc("GET /metrics", s.metrics)
		mux.Handle("/", localOnly(guarded(page)))
		return s.under(mux)
	}
	// Public: /metrics is left out, so it is a 404 like any other unknown path.
	mux.Handle("/", anyHost(guarded(s.public.limited(s.limiter, page))))
	return s.public.sized(s.under(mux))
}

// localOnly turns away requests for any other host name. There are no logins, so
// without this a web page elsewhere could point a name of its own at 127.0.0.1
// and read the town through the visitor's browser.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "localhost" && host != "127.0.0.1" && host != "[::1]" && host != "::1" {
			http.Error(w, "Undo Town only answers on localhost.", http.StatusForbidden)
			return
		}
		safeHeaders(w)
		next.ServeHTTP(w, r)
	})
}

// --- JSON shapes ---

type jsonChange struct {
	Table string             `json:"table"`
	Op    string             `json:"op"`
	Old   map[string]*string `json:"old,omitempty"`
	New   map[string]*string `json:"new,omitempty"`
}

type jsonRecord struct {
	Seq     uint64           `json:"seq"`
	Kind    string           `json:"kind"`
	Time    int64            `json:"time"` // milliseconds
	LSN     string           `json:"lsn"`
	XID     uint32           `json:"xid,omitempty"`
	Text    string           `json:"text"`
	Gap     bool             `json:"gap,omitempty"`
	Counts  []describe.Count `json:"counts,omitempty"`
	Total   int              `json:"total"` // rows touched, however many are listed
	Changes []jsonChange     `json:"changes,omitempty"`

	Townsfolk bool       `json:"townsfolk,omitempty"` // ordinary life, not somebody's doing
	Same      bool       `json:"same,omitempty"`      // it left every row as it was, so there is nothing to undo
	Undone    string     `json:"undone,omitempty"`    // "yes", or "partly" if something is still missing
	Undoes    uint64     `json:"undoes,omitempty"`    // this is the undo of that record
	Restores  *jsonPast  `json:"restores,omitempty"`  // this put a row or a table back as it was
	Left      string     `json:"left,omitempty"`      // what that undo or restore left alone, and why
	Marks     []jsonMark `json:"marks,omitempty"`     // records that this one changes the Undone of
}

type jsonMark struct {
	Seq    uint64 `json:"seq"`
	Undone string `json:"undone"`
}

// jsonPast is where a restore got its values from.
type jsonPast struct {
	Seq  uint64 `json:"seq"`           // how it was after this record, or before it if Row is set
	Time int64  `json:"time"`          // milliseconds
	Row  bool   `json:"row,omitempty"` // it took back what that record did to one row
}

// repair fills in what r says about undoing or restoring.
func (s *Server) repair(r *history.Record, out *jsonRecord) {
	p := r.Repairs()
	out.Left = p.Left
	switch p.How {
	case history.WholeUndo:
		out.Undoes = p.Of
	case history.RowUndo, history.Restore:
		out.Restores = &jsonPast{p.Of, s.store.TimeOf(p.Of).UnixMilli(), p.How == history.RowUndo}
	}
}

func (s *Server) undone(seq uint64) string {
	switch undone, partly := s.store.Undone(seq); {
	case partly:
		return "partly"
	case undone:
		return "yes"
	}
	return ""
}

// marks follows an undo back to what it undid. If that was an undo as well, then
// what that one had undone counts again, and so on.
func (s *Server) marks(r *history.Record) (out []jsonMark) {
	for {
		of, _, _ := r.Undoes()
		if of == 0 {
			return out
		}
		out = append(out, jsonMark{of, s.undone(of)})
		next, err := s.store.Read(of)
		if err != nil {
			return out
		}
		r = next
	}
}

// lsnText prints a log position the way Postgres does.
func lsnText(v uint64) string { return fmt.Sprintf("%X/%X", v>>32, uint32(v)) }

// lookup helps to put a record into words.
func (s *Server) lookup(seq uint64) describe.Lookup {
	tables := s.store.Tables(seq)
	return describe.Lookup{Table: func(name string) *history.Table { return tables[name] }, Building: s.buildingName}
}

// describe turns a record into JSON, with at most limit of its changes.
func (s *Server) describe(r *history.Record, look describe.Lookup, limit int) jsonRecord {
	tables := s.store.Tables(r.Seq)
	out := jsonRecord{Seq: r.Seq, Kind: r.Kind.String(), Time: r.Time.UnixMilli(), LSN: lsnText(r.LSN),
		XID: r.XID, Gap: r.Gap, Text: describe.Text(r, look), Counts: describe.Counts(r),
		Townsfolk: r.Label == town.Signature, Same: r.Kind == history.Txn && r.Same(), Undone: s.undone(r.Seq), Marks: s.marks(r)}
	s.repair(r, &out)
	for _, c := range out.Counts {
		out.Total += c.N
	}
	for i := range r.Changes[:min(limit, len(r.Changes))] {
		c := &r.Changes[i]
		t := tables[c.Table]
		out.Changes = append(out.Changes, jsonChange{c.Table, c.Op.String(), namedRow(t, c.Old), namedRow(t, c.New)})
	}
	return out
}

func namedRow(t *history.Table, row history.Row) map[string]*string {
	if row == nil || t == nil {
		return nil
	}
	m := make(map[string]*string, len(row))
	for i, v := range row {
		if v.Null {
			m[t.Columns[i].Name] = nil
		} else {
			m[t.Columns[i].Name] = &v.Text
		}
	}
	return m
}

// buildingName finds a building's present name. If it's gone, the caller makes do
// with its number.
func (s *Server) buildingName(id string) (name string) {
	s.store.View(func(st *history.State) { name = nameIn(st, id) })
	return name
}

func nameIn(st *history.State, id string) string {
	t := st.Tables["buildings"]
	if t == nil || len(t.Key) != 1 {
		return ""
	}
	probe := make(history.Row, len(t.Columns))
	probe[t.Key[0]] = history.Text(id)
	row := t.Rows[t.KeyOf(probe)]
	for i, c := range t.Columns {
		if c.Name == "name" && row != nil {
			return row[i].Text
		}
	}
	return ""
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// --- Requests ---

type jsonTable struct {
	Stopped string               `json:"stopped,omitempty"`
	Rows    []map[string]*string `json:"rows"`
}

type jsonState struct {
	Seq    uint64               `json:"seq"`
	Time   int64                `json:"time"`
	Newest bool                 `json:"newest"`         // nothing has happened since
	Last   *jsonRecord          `json:"last,omitempty"` // the last thing that had happened, when looking back
	Tables map[string]jsonTable `json:"tables"`
}

func describeState(st *history.State) jsonState {
	out := jsonState{Seq: st.Seq, Time: st.Time.UnixMilli(), Tables: map[string]jsonTable{}}
	for name, t := range st.Tables {
		jt := jsonTable{Stopped: t.Stopped, Rows: make([]map[string]*string, 0, len(t.Rows))}
		for _, row := range t.Rows {
			jt.Rows = append(jt.Rows, namedRow(&t.Table, row))
		}
		out.Tables[name] = jt
	}
	return out
}

// state sends every table as it is at the newest record. Two ways of asking give a
// past moment instead:
//
//	/api/state?at=1767225600000    as it was at that time, in milliseconds
//	/api/state?seq=120&step=-1     as it was one change before record 120
//
// The past comes from the history files alone. This never goes near the database.
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !q.Has("at") && !q.Has("seq") {
		var out jsonState
		s.store.View(func(st *history.State) { out = describeState(st) })
		out.Newest = true
		writeJSON(w, out)
		return
	}
	var seq uint64
	var err error
	if q.Has("at") {
		var ms int64
		ms, err = strconv.ParseInt(q.Get("at"), 10, 64)
		// The whole of that millisecond, because the page knows no finer times.
		seq = s.store.Step(s.store.SeqAt(time.UnixMilli(ms+1).Add(-time.Microsecond)), 0)
	} else {
		by := 0
		if q.Has("step") {
			by, err = strconv.Atoi(q.Get("step"))
		}
		if err == nil {
			seq, err = strconv.ParseUint(q.Get("seq"), 10, 64)
		}
		seq = s.store.Step(seq, by)
	}
	if err != nil {
		http.Error(w, "Which moment would you like to see?", http.StatusBadRequest)
		return
	}

	s.rewinding.Lock()
	defer s.rewinding.Unlock()
	if r.Context().Err() != nil {
		return // the slider has moved on
	}
	begun := time.Now()
	st, err := s.store.StateAt(seq)
	took := time.Since(begun)
	var last *history.Record
	if err == nil {
		last, err = s.store.Read(seq)
	}
	if err != nil {
		s.log.Error("rewinding", "record", seq, "reason", err)
		http.Error(w, "That moment couldn't be read from the history.", http.StatusInternalServerError)
		return
	}
	s.rewinds.Add(1)
	s.lastRewind.Store(int64(took))
	out := describeState(st)
	out.Newest = seq == s.store.Step(s.store.Last(), 0)
	look := s.lookup(seq)
	look.Building = func(id string) string { return nameIn(st, id) } // as it was called then
	out.Last = &jsonRecord{Seq: seq, Kind: last.Kind.String(), Time: last.Time.UnixMilli(), Text: describe.Text(last, look)}
	s.signals.send(jsonSignal{Kind: "rewind", Seq: seq, Done: true, Text: out.Last.Text})
	writeJSON(w, out)
}

type jsonTimeline struct {
	First  int64              `json:"first"` // when the history begins. All times are in milliseconds.
	From   int64              `json:"from"`
	To     int64              `json:"to"`
	Step   int64              `json:"step"`
	Bars   [][2]int64         `json:"bars"` // when, and how many rows everyday life changed
	Marks  []jsonTimelineMark `json:"marks"`
	Pauses [][2]int64         `json:"pauses"` // long quiet times, which the slider folds up
	Paused [][]int64          `json:"paused"` // when the townsfolk were paused. An end of 0 means still; a third number 1 means they dozed.
}

type jsonTimelineMark struct {
	Seq  uint64 `json:"seq"`
	Time int64  `json:"time"`
	Rows int    `json:"rows"`
	Kind string `json:"kind"`
}

// timeline sums up the history for the slider: /api/timeline?span=600&keep=1767225600000
// covers the last 600 seconds, or more if the moment in keep is longer ago. Without
// a span it covers everything.
func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	const bars = 300
	now := time.Now()
	from := time.Time{}
	if span, _ := strconv.Atoi(r.FormValue("span")); span > 0 {
		from = now.Add(-time.Duration(min(span, 1e9)) * time.Second)
		if keep, err := strconv.ParseInt(r.FormValue("keep"), 10, 64); err == nil && keep < from.UnixMilli() {
			from = time.UnixMilli(keep)
		}
	}
	tl := s.store.Timeline(from, now, bars)
	paused, _ := s.folk.stretches(r.Context(), 3*time.Second, true)
	out := jsonTimeline{First: tl.First.UnixMilli(), From: tl.From.UnixMilli(), To: tl.To.UnixMilli(), Step: tl.Step.Milliseconds(), Bars: [][2]int64{}, Marks: []jsonTimelineMark{}, Pauses: [][2]int64{},
		Paused: pausedStretches(paused, tl.From)}
	for _, b := range tl.Bars {
		out.Bars = append(out.Bars, [2]int64{b.Start.UnixMilli(), int64(b.Rows)})
	}
	for _, m := range tl.Marks {
		kind := map[history.MarkKind]string{history.ByHand: "hand", history.Undoing: "undo", history.Trouble: "trouble"}[m.Kind]
		out.Marks = append(out.Marks, jsonTimelineMark{m.Seq, m.Time.UnixMilli(), m.Rows, kind})
	}
	for _, p := range tl.Pauses {
		out.Pauses = append(out.Pauses, [2]int64{p.From.UnixMilli(), p.To.UnixMilli()})
	}
	writeJSON(w, out)
}

// history lists records, newest first: /api/history?before=120&limit=50&min=5
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	olderThan, _ := strconv.ParseUint(r.FormValue("before"), 10, 64)
	limit, _ := strconv.Atoi(r.FormValue("limit"))
	if limit < 1 || limit > 200 {
		limit = 50
	}
	minRows, _ := strconv.Atoi(r.FormValue("min"))
	recs, err := s.store.List(olderThan, limit, minRows)
	if err != nil {
		s.log.Error("listing history", "reason", err)
		http.Error(w, "The history couldn't be read.", http.StatusInternalServerError)
		return
	}
	out := make([]jsonRecord, 0, len(recs))
	if len(recs) > 0 {
		names := s.namesThen(recs[0].Seq, recs[len(recs)-1].Seq)
		for _, rec := range recs {
			look := s.lookup(rec.Seq)
			look.Building = names
			out = append(out, s.describe(rec, look, 100))
		}
	}
	writeJSON(w, out)
}

// namesThen finds the names of buildings for a list of records. Buildings that are
// gone by now are called what they were called at the end of the list, or else before
// it began. Those two moments are only rebuilt if they are needed.
func (s *Server) namesThen(newest, oldest uint64) func(id string) string {
	then := func(seq uint64) func() *history.State {
		return sync.OnceValue(func() *history.State {
			st, err := s.store.StateAt(seq)
			if err != nil {
				s.log.Error("looking up old names", "reason", err)
				return &history.State{}
			}
			return st
		})
	}
	after, before := then(newest), then(max(oldest, 2)-1)
	return func(id string) string {
		if name := s.buildingName(id); name != "" {
			return name
		}
		if name := nameIn(after(), id); name != "" {
			return name
		}
		return nameIn(before(), id)
	}
}

type jsonRow struct {
	Changes []jsonRowChange `json:"changes"`
	Next    string          `json:"next,omitempty"` // the query for older ones, if there are any
}

type jsonRowChange struct {
	Seq       uint64             `json:"seq"`
	Kind      string             `json:"kind"`
	Time      int64              `json:"time"`
	Text      string             `json:"text"`
	Old       map[string]*string `json:"old,omitempty"`
	New       map[string]*string `json:"new,omitempty"`
	Key       []string           `json:"key,omitempty"`    // what to call the row when undoing this
	Others    int                `json:"others,omitempty"` // other changes in the same transaction
	Townsfolk bool               `json:"townsfolk,omitempty"`
	Gap       bool               `json:"gap,omitempty"`
	Undoes    uint64             `json:"undoes,omitempty"` // what this did to the row was to take back that record
	Partly    bool               `json:"partly,omitempty"` // but something was still missing
	Restores  *jsonPast          `json:"restores,omitempty"`
	Left      string             `json:"left,omitempty"`
}

// row lists what happened to one row, newest first:
// /api/row?table=buildings&key=7&before=120. A key of more columns is given as
// &key=3&key=5. The answer says how to ask for older changes.
func (s *Server) row(w http.ResponseWriter, r *http.Request) {
	const limit = 60
	q := r.URL.Query()
	table := q.Get("table")
	before, _ := strconv.ParseUint(q.Get("before"), 10, 64)
	list, next, err := s.store.RowHistory(table, q["key"], before, limit)
	if errors.Is(err, history.ErrNoSuchRow) {
		http.Error(w, "There is no such row in the history.", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("listing the history of a row", "table", table, "key", q["key"], "reason", err)
		http.Error(w, "The history couldn't be read.", http.StatusInternalServerError)
		return
	}
	out := jsonRow{Changes: []jsonRowChange{}}
	var names func(string) string
	if len(list) > 0 {
		names = s.namesThen(list[0].Seq, list[len(list)-1].Seq)
	}
	for _, c := range list {
		t := s.store.Tables(c.Seq)[table]
		j := jsonRowChange{Seq: c.Seq, Kind: c.Kind.String(), Time: c.Time.UnixMilli(), Gap: c.Gap, Others: c.Others,
			Old: namedRow(t, c.Old), New: namedRow(t, c.New), Townsfolk: c.Label == town.Signature}
		look := s.lookup(c.Seq)
		look.Building = names
		if c.Kind == history.Txn {
			// Put into words what happened to this row, as if it were all there was.
			mine := history.Record{Seq: c.Seq, Kind: c.Kind, Label: c.Label, Changes: []history.Change{{Table: table, Op: history.Update, Old: c.Old, New: c.New}}}
			at := c.New
			if c.New == nil {
				mine.Changes[0].Op = history.Delete
				at = c.Old
			} else if c.Old == nil {
				mine.Changes[0].Op = history.Insert
			}
			j.Text, j.Key = describe.Text(&mine, look), t.KeyValues(at)
			p := c.Repairs()
			j.Partly = p.Partly
			if p.How != history.Restore {
				j.Undoes = p.Of
			}
			about := jsonRecord{}
			s.repair(c.Record, &about)
			j.Restores, j.Left = about.Restores, about.Left
		} else {
			j.Text = describe.Text(c.Record, look)
		}
		out.Changes = append(out.Changes, j)
	}
	if next != nil {
		out.Next = url.Values{"table": {table}, "key": next.Key, "before": {strconv.FormatUint(next.Before, 10)}}.Encode()
	}
	writeJSON(w, out)
}

type jsonStats struct {
	State     string            `json:"state"`
	Detail    string            `json:"detail,omitempty"`
	Records   uint64            `json:"records"`
	PerSecond float64           `json:"perSecond"`
	DelayMs   float64           `json:"delayMs"`
	RewindMs  float64           `json:"rewindMs"` // the newest one, or 0 if there was none
	LogBytes  int64             `json:"logBytes"`
	SnapBytes int64             `json:"snapBytes"`
	Segments  int               `json:"segments"`
	Snapshots int               `json:"snapshots"`
	Stopped   map[string]string `json:"stopped,omitempty"`
	Gap       *jsonRecord       `json:"gap,omitempty"`
	Mismatch  string            `json:"mismatch,omitempty"`
	Townsfolk *jsonTownsfolk    `json:"townsfolk,omitempty"` // missing if the database can't be asked
	Watching  int64             `json:"watching"`            // live streams open, this one included
}

func (s *Server) stats() jsonStats {
	status, disk := s.rec.Status(), s.store.Stats()
	counts, rate := s.rec.Meter().Read(time.Now())
	out := jsonStats{State: status.State, Detail: status.Detail, Records: disk.Records, PerSecond: rate,
		DelayMs: float64(counts.Delay.Microseconds()) / 1000, RewindMs: float64(s.lastRewind.Load()) / 1e6, LogBytes: disk.LogBytes, SnapBytes: disk.SnapBytes,
		Segments: disk.Segments, Snapshots: disk.Snapshots, Stopped: map[string]string{}, Watching: s.watching.Load()}
	s.store.View(func(st *history.State) {
		for name, t := range st.Tables {
			if t.Stopped != "" {
				out.Stopped[name] = t.Stopped
			}
		}
	})
	if g := s.store.LastGap(); g != nil {
		r := s.describe(g, s.lookup(g.Seq), 0)
		out.Gap = &r
	}
	if err := s.store.Mismatch(); err != nil {
		out.Mismatch = err.Error()
	}
	if list, ok := s.folk.stretches(context.Background(), time.Second, false); ok {
		folk := describeTownsfolk(list)
		out.Townsfolk = &folk
	}
	return out
}

const (
	maxBehind  = 300  // records a page may lag before it is told to start afresh
	maxChanges = 2000 // rows in one event. After a bigger change the page reloads.
)

// events streams records as they are stored, as server-sent events. The page says
// which record it has (?after=), so nothing falls between loading and listening.
//
// There is no queue per visitor. Each stream remembers its place and reads on from
// the store, so a slow one costs nothing and can't hold up the recorder.
//
// The architecture page asks with ?after=now&diagram=1: it starts at the newest
// record, needs only the first few rows of each, and also gets the signals (see
// signals.go) about requests that are on their way to Postgres.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseUint(r.FormValue("after"), 10, 64)
	if r.FormValue("after") == "now" {
		after = s.store.Last()
	}
	diagram := r.FormValue("diagram") != ""
	rows := maxChanges
	var heard uint64           // signals sent so far
	var signal <-chan struct{} // closes at the next one. Left nil without diagram, so it never fires.
	if diagram {
		rows = 3
		_, heard, signal = s.signals.since(^uint64(0))
	}
	open := s.watching.Add(1)
	defer s.watching.Add(-1)
	if s.public.On && open > s.public.MaxStreams {
		// The page tries again by itself a little later.
		w.Header().Set("Retry-After", "5")
		http.Error(w, "The town has as many visitors as it can take just now.", http.StatusServiceUnavailable)
		return
	}
	// Somebody is watching: if the townsfolk dozed off, they wake up now.
	s.rouse(r.Context())
	// In public mode a stream ends after a while, so that pages left open
	// with nobody looking don't keep their place for ever. The page opens a
	// new one at once if somebody is using it, and otherwise waits until
	// somebody does. Locally there is no end: idle never fires.
	var idle <-chan time.Time
	if s.public.On {
		t := time.NewTimer(s.public.StreamIdle)
		defer t.Stop()
		idle = t.C
	}
	if id, err := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64); err == nil {
		after = id // the browser reconnected by itself
	}
	w.Header().Set("Content-Type", "text/event-stream")
	out := http.NewResponseController(w)
	send := func(event string, id uint64, v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		out.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if id > 0 {
			fmt.Fprintf(w, "id: %d\n", id)
		}
		_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		return err
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	if send("stats", 0, s.stats()) != nil {
		return
	}
	for {
		changed := s.store.Changed() // before looking, so that nothing slips by
		last := s.store.Last()
		// Signals go first: an undo leaves before its record can come back.
		if diagram {
			var list []jsonSignal
			list, heard, signal = s.signals.since(heard)
			for _, sig := range list {
				if send("signal", 0, sig) != nil {
					return
				}
			}
		}
		if after > last || last-after > maxBehind {
			after = last
			if send("reload", after, after) != nil {
				return
			}
		}
		err := s.store.Range(after+1, last, func(rec *history.Record) error {
			after = rec.Seq
			switch {
			case rec.Kind == history.Position:
				return nil
			case len(rec.Changes) > maxChanges || rec.Kind == history.Start:
				return send("reload", rec.Seq, rec.Seq)
			}
			return send("record", rec.Seq, s.describe(rec, s.lookup(rec.Seq), rows))
		})
		if err != nil || out.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-signal:
		case <-tick.C:
			if send("stats", 0, s.stats()) != nil {
				return
			}
		case <-idle:
			send("bye", after, s.public.StreamIdle.Milliseconds())
			out.Flush()
			return
		}
	}
}

// Serve answers on addr until ctx ends. In public mode (p.On) it also limits
// the size of request headers and closes idle connections.
func Serve(ctx context.Context, addr string, h http.Handler, p Public) error {
	srv := newServer(addr, h, p)
	// Streams never end by themselves, so end them together with ctx.
	srv.BaseContext = func(net.Listener) context.Context { return ctx }
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(stop)
	}
}

func newServer(addr string, h http.Handler, p Public) *http.Server {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	if p.On {
		// Go allows this plus 4 KiB, and answers 431 beyond that.
		srv.MaxHeaderBytes = p.MaxHeader
		srv.IdleTimeout = time.Minute
	}
	return srv
}

// health answers 200 while the recorder follows the change feed, and 503 with
// the reason while it is starting or waiting for the database.
func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	st := s.status()
	if st.State != "recording" {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	fmt.Fprintln(w, strings.TrimSuffix(st.State+": "+st.Detail, ": "))
}
