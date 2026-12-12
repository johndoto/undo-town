// Package web serves the page, a live stream of what gets recorded, and metrics.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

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
}

func New(store *history.Store, rec *recorder.Recorder, databaseURL string, log *slog.Logger) *Server {
	return &Server{store, rec, log, databaseURL, undo.New(databaseURL, store)}
}

func (s *Server) Handler() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err)
	}
	page := http.NewServeMux()
	page.Handle("GET /", http.FileServerFS(files))
	page.HandleFunc("GET /town.map", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, town.Map)
	})
	page.HandleFunc("GET /api/state", s.state)
	page.HandleFunc("GET /api/history", s.history)
	page.HandleFunc("GET /api/events", s.events)
	page.HandleFunc("GET /api/disasters", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, town.Disasters) })
	page.HandleFunc("POST /api/disasters/{id}", s.strike)
	page.HandleFunc("POST /api/undo/{seq}", s.takeBack)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", s.metrics)
	// There are no logins, so any page on the web could try to send a visitor's
	// browser here. Requests that change something must come from our own page.
	mux.Handle("/", localOnly(http.NewCrossOriginProtection().Handler(page)))
	return mux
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
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-cache")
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
	Left      string     `json:"left,omitempty"`      // what that undo left alone, and why
	Marks     []jsonMark `json:"marks,omitempty"`     // records that this one changes the Undone of
}

type jsonMark struct {
	Seq    uint64 `json:"seq"`
	Undone string `json:"undone"`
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
func (s *Server) describe(r *history.Record, limit int) jsonRecord {
	tables := s.store.Tables(r.Seq)
	look := s.lookup(r.Seq)
	out := jsonRecord{Seq: r.Seq, Kind: r.Kind.String(), Time: r.Time.UnixMilli(), LSN: lsnText(r.LSN),
		XID: r.XID, Gap: r.Gap, Text: describe.Text(r, look), Counts: describe.Counts(r),
		Townsfolk: r.Label == town.Signature, Same: r.Kind == history.Txn && r.Same(), Undone: s.undone(r.Seq), Marks: s.marks(r)}
	out.Undoes, _, out.Left = r.Undoes()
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
	s.store.View(func(st *history.State) {
		t := st.Tables["buildings"]
		if t == nil || len(t.Key) != 1 {
			return
		}
		probe := make(history.Row, len(t.Columns))
		probe[t.Key[0]] = history.Text(id)
		row := t.Rows[t.KeyOf(probe)]
		for i, c := range t.Columns {
			if c.Name == "name" && row != nil {
				name = row[i].Text
			}
		}
	})
	return name
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// --- Requests ---

// state sends every table as it is at the newest record.
func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	type table struct {
		Stopped string               `json:"stopped,omitempty"`
		Rows    []map[string]*string `json:"rows"`
	}
	out := struct {
		Seq    uint64           `json:"seq"`
		Time   int64            `json:"time"`
		Tables map[string]table `json:"tables"`
	}{Tables: map[string]table{}}
	s.store.View(func(st *history.State) {
		out.Seq, out.Time = st.Seq, st.Time.UnixMilli()
		for name, t := range st.Tables {
			jt := table{Stopped: t.Stopped, Rows: make([]map[string]*string, 0, len(t.Rows))}
			for _, row := range t.Rows {
				jt.Rows = append(jt.Rows, namedRow(&t.Table, row))
			}
			out.Tables[name] = jt
		}
	})
	writeJSON(w, out)
}

// history lists records, newest first: /api/history?before=120&limit=50&min=5
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	before, _ := strconv.ParseUint(r.FormValue("before"), 10, 64)
	limit, _ := strconv.Atoi(r.FormValue("limit"))
	if limit < 1 || limit > 200 {
		limit = 50
	}
	minRows, _ := strconv.Atoi(r.FormValue("min"))
	recs, err := s.store.List(before, limit, minRows)
	if err != nil {
		s.log.Error("listing history", "reason", err)
		http.Error(w, "The history couldn't be read.", http.StatusInternalServerError)
		return
	}
	out := make([]jsonRecord, 0, len(recs))
	for _, rec := range recs {
		out = append(out, s.describe(rec, 100))
	}
	writeJSON(w, out)
}

type jsonStats struct {
	State     string            `json:"state"`
	Detail    string            `json:"detail,omitempty"`
	Records   uint64            `json:"records"`
	PerSecond float64           `json:"perSecond"`
	DelayMs   float64           `json:"delayMs"`
	LogBytes  int64             `json:"logBytes"`
	SnapBytes int64             `json:"snapBytes"`
	Segments  int               `json:"segments"`
	Snapshots int               `json:"snapshots"`
	Stopped   map[string]string `json:"stopped,omitempty"`
	Gap       *jsonRecord       `json:"gap,omitempty"`
	Mismatch  string            `json:"mismatch,omitempty"`
}

func (s *Server) stats() jsonStats {
	status, disk := s.rec.Status(), s.store.Stats()
	counts, rate := s.rec.Meter().Read(time.Now())
	out := jsonStats{State: status.State, Detail: status.Detail, Records: disk.Records, PerSecond: rate,
		DelayMs: float64(counts.Delay.Microseconds()) / 1000, LogBytes: disk.LogBytes, SnapBytes: disk.SnapBytes,
		Segments: disk.Segments, Snapshots: disk.Snapshots, Stopped: map[string]string{}}
	s.store.View(func(st *history.State) {
		for name, t := range st.Tables {
			if t.Stopped != "" {
				out.Stopped[name] = t.Stopped
			}
		}
	})
	if g := s.store.LastGap(); g != nil {
		r := s.describe(g, 0)
		out.Gap = &r
	}
	if err := s.store.Mismatch(); err != nil {
		out.Mismatch = err.Error()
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
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseUint(r.FormValue("after"), 10, 64)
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
			return send("record", rec.Seq, s.describe(rec, maxChanges))
		})
		if err != nil || out.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-tick.C:
			if send("stats", 0, s.stats()) != nil {
				return
			}
		}
	}
}

// Serve answers on addr until ctx ends.
func Serve(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second,
		// Streams never end by themselves, so end them together with ctx.
		BaseContext: func(net.Listener) context.Context { return ctx }}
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
