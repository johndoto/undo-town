package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
	"undo-town/internal/undo"
)

// The requests here are the only ones that change the live database. They answer as
// soon as Postgres has committed. What happened then reaches the page the same way as
// everything else, through the change feed.

type jsonRepair struct {
	Changed bool   `json:"changed"` // false if there was nothing (left) to put back
	Text    string `json:"text"`
	Left    string `json:"left,omitempty"`
}

// takeBack undoes one record, or what it did to one row:
//
//	POST /api/undo/123
//	POST /api/undo/123?table=buildings&key=7
func (s *Server) takeBack(w http.ResponseWriter, r *http.Request) {
	s.repairWith(w, r, "undo", "It's all there already.", func(ctx context.Context, seq uint64, table string, key []string) (*undo.Result, error) {
		if table != "" {
			return s.undo.UndoRow(ctx, seq, table, key)
		}
		return s.undo.Undo(ctx, seq)
	})
}

// restore puts one row or a whole table back as it was just after a record:
//
//	POST /api/restore/123?table=buildings&key=7
//	POST /api/restore/123?table=buildings
func (s *Server) restore(w http.ResponseWriter, r *http.Request) {
	s.repairWith(w, r, "restore", "It's still just as it was then.", func(ctx context.Context, seq uint64, table string, key []string) (*undo.Result, error) {
		if len(key) > 0 {
			return s.undo.RestoreRow(ctx, seq, table, key)
		}
		return s.undo.RestoreTable(ctx, seq, table)
	})
}

// kind names the request in the signals to the architecture page: "undo" or "restore".
func (s *Server) repairWith(w http.ResponseWriter, r *http.Request, kind, already string, do func(ctx context.Context, seq uint64, table string, key []string) (*undo.Result, error)) {
	q := r.URL.Query()
	table, key := q.Get("table"), q["key"]
	seq, err := strconv.ParseUint(r.PathValue("seq"), 10, 64)
	if err != nil || table == "" && len(q) > 0 {
		http.Error(w, "What should be put back?", http.StatusBadRequest)
		return
	}
	// The diagram sends a dot from the page towards Postgres now, and says how it
	// went once it's over.
	s.signals.send(jsonSignal{Kind: kind, Seq: seq})
	done := jsonSignal{Kind: kind, Seq: seq, Done: true, Text: "That didn't work."}
	defer func() { s.signals.send(done) }()
	// Closing the page halfway is no reason to stop, so this has its own clock.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	res, err := do(ctx, seq, table, key)
	var problem undo.Problem
	if errors.As(err, &problem) {
		done.Text = problem.Error()
		http.Error(w, problem.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		s.log.Error("putting back failed", "request", r.URL.Path, "table", table, "key", key, "reason", err)
		http.Error(w, "The database can't be reached or gave an error. The recorder's log says more.", http.StatusBadGateway)
		return
	}
	look := s.lookup(seq)
	out := jsonRepair{Changed: len(res.Changes) > 0, Left: describe.LeftAlone(res.Left, look)}
	switch {
	case out.Changed:
		out.Text = describe.Text(&history.Record{Seq: seq + 1, Kind: history.Txn, Label: res.Label, Changes: res.Changes}, look)
	case out.Left != "":
		out.Text = "Nothing could be put back."
	default:
		out.Text = "Nothing to put back. " + already
	}
	done.Changed, done.Text = out.Changed, out.Text
	s.log.Info("put back", "request", r.URL.Path, "table", table, "key", key, "rows", len(res.Changes), "left alone", len(res.Left))
	writeJSON(w, out)
}

// strike runs one of the disasters: POST /api/disasters/delete-buildings
func (s *Server) strike(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	rows, err := s.strikeWith(ctx, r.PathValue("id"), int64(s.public.MaxRows))
	var big town.TooBig
	switch {
	case errors.Is(err, town.ErrNoSuchDisaster):
		http.Error(w, "There is no such disaster.", http.StatusNotFound)
	case errors.As(err, &big):
		http.Error(w, big.Error(), http.StatusConflict)
	case err != nil:
		s.log.Error("disaster failed", "id", r.PathValue("id"), "reason", err)
		http.Error(w, "The database wouldn't do it. The town is safe, for now.", http.StatusBadGateway)
	default:
		writeJSON(w, map[string]int64{"rows": rows})
	}
}

func (s *Server) strikeInDatabase(ctx context.Context, id string, maxRows int64) (int64, error) {
	// Unknown ones are turned away before the database is bothered.
	if !slices.ContainsFunc(town.Disasters, func(d town.Disaster) bool { return d.ID == id }) {
		return 0, town.ErrNoSuchDisaster
	}
	conn, err := recorder.Connect(ctx, s.url, "undo-town disasters")
	if err != nil {
		return 0, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	return town.StrikeWithin(ctx, conn, id, maxRows)
}
