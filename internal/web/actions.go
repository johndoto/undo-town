package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
	"undo-town/internal/undo"
)

// The two requests here are the only ones that change the live database. Both
// answer as soon as Postgres has committed. What happened then reaches the page
// the same way as everything else, through the change feed.

type jsonUndo struct {
	Changed bool   `json:"changed"` // false if there was nothing (left) to put back
	Text    string `json:"text"`
	Left    string `json:"left,omitempty"`
}

// takeBack undoes one record: POST /api/undo/123
func (s *Server) takeBack(w http.ResponseWriter, r *http.Request) {
	seq, err := strconv.ParseUint(r.PathValue("seq"), 10, 64)
	if err != nil {
		http.Error(w, "Which change should be undone?", http.StatusBadRequest)
		return
	}
	// Closing the page halfway is no reason to stop, so this has its own clock.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	res, err := s.undo.Undo(ctx, seq)
	var problem undo.Problem
	if errors.As(err, &problem) {
		http.Error(w, problem.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		s.log.Error("undo failed", "record", seq, "reason", err)
		http.Error(w, "The database can't be reached or gave an error. The recorder's log says more.", http.StatusBadGateway)
		return
	}
	look := s.lookup(seq)
	out := jsonUndo{Changed: len(res.Changes) > 0, Left: describe.LeftAlone(res.Left, look)}
	switch {
	case out.Changed:
		out.Text = describe.Text(&history.Record{Seq: seq + 1, Kind: history.Txn, Label: history.UndoLabel(seq, false, ""), Changes: res.Changes}, look)
	case out.Left != "":
		out.Text = "Nothing could be put back."
	default:
		out.Text = "Nothing to put back. It's all there already."
	}
	s.log.Info("undo", "record", seq, "rows", len(res.Changes), "left alone", len(res.Left))
	writeJSON(w, out)
}

// strike runs one of the disasters: POST /api/disasters/delete-buildings
func (s *Server) strike(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var rows int64
	conn, err := recorder.Connect(ctx, s.url, "undo-town disasters")
	if err == nil {
		defer conn.Close(context.WithoutCancel(ctx))
		rows, err = town.Strike(ctx, conn, r.PathValue("id"))
	}
	if errors.Is(err, town.ErrNoSuchDisaster) {
		http.Error(w, "There is no such disaster.", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("disaster failed", "id", r.PathValue("id"), "reason", err)
		http.Error(w, "The database wouldn't do it. The town is safe, for now.", http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]int64{"rows": rows})
}
