package recorder

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"undo-town/internal/history"
)

const (
	// Slot is the replication slot: Postgres's bookmark for how far we have read.
	// Postgres keeps its log from the bookmark onwards until we move it.
	Slot = "undo_town"
	// Publication is the list of tables whose changes we get.
	Publication = "undo_town"

	// A batch is written to disk as soon as the feed is quiet for a moment, or
	// when it gets this big or this old. Waiting a little lets many small
	// transactions share one slow disk flush.
	quiet      = time.Millisecond
	batchBytes = 1 << 20
	batchAge   = 20 * time.Millisecond

	// How often to tell Postgres where we are when nothing happens.
	confirmEvery = 10 * time.Second
)

// Recorder moves committed transactions from Postgres into a history store.
type Recorder struct {
	url   string
	store *history.Store
	log   *slog.Logger
	meter *Meter

	mu     sync.Mutex
	status Status
}

// Status is what the page shows about the recorder.
type Status struct {
	State  string // "starting", "recording" or "waiting"
	Detail string
}

func New(url string, store *history.Store, log *slog.Logger) *Recorder {
	return &Recorder{url: url, store: store, log: log, meter: newMeter(), status: Status{State: "starting"}}
}

func (r *Recorder) Meter() *Meter { return r.meter }

func (r *Recorder) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *Recorder) setStatus(state, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = Status{state, detail}
}

// storeError is a failure to write the history itself. Trying again in the same
// process wouldn't be safe, so it ends the program. Restarting checks the files.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

var errNoTables = errors.New("there are no tables to record yet")

// Run records until ctx ends, reconnecting whenever the database goes away.
// It only returns an error if the history can't be written.
func (r *Recorder) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		err := r.session(ctx)
		var se storeError
		if errors.As(err, &se) {
			return err
		}
		if ctx.Err() != nil {
			break
		}
		detail := "Can't reach the database. Trying again."
		if errors.Is(err, errNoTables) {
			detail = "Waiting for the town to be built."
		}
		r.setStatus("waiting", detail)
		r.log.Warn("not recording, will try again", "reason", err)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	return nil
}

// session connects, makes sure history and slot belong together, and then
// follows the feed until something breaks.
func (r *Recorder) session(ctx context.Context) error {
	sql, err := connect(ctx, r.url, "undo-town recorder", false)
	if err != nil {
		return err
	}
	defer hangUp(sql)
	repl, err := connect(ctx, r.url, "undo-town recorder", true)
	if err != nil {
		return err
	}
	defer hangUp(repl)

	sys, err := pglogrepl.IdentifySystem(ctx, repl.PgConn())
	if err != nil {
		return err
	}
	why, gap, err := r.whyStartOver(ctx, sql, sys.SystemID)
	if err != nil {
		return err
	}
	if why != "" {
		if err := r.startOver(ctx, sql, repl, sys.SystemID, why, gap); err != nil {
			return err
		}
	}
	hangUp(sql)

	// Ask for everything after the last transaction on disk. If the slot's old
	// connection is still closing this fails, and Run tries again.
	from := pglogrepl.LSN(r.store.LastLSN())
	err = pglogrepl.StartReplication(ctx, repl.PgConn(), Slot, from, pglogrepl.StartReplicationOptions{
		Mode:       pglogrepl.LogicalReplication,
		PluginArgs: []string{"proto_version '1'", "publication_names '" + Publication + "'", "messages 'true'"},
	})
	if err != nil {
		return err
	}
	r.setStatus("recording", "")
	r.log.Info("recording", "from", from, "records", r.store.Last())
	return r.follow(ctx, repl.PgConn())
}

func hangUp(c *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Close(ctx)
}

// whyStartOver decides whether the history on disk and the slot in Postgres still
// fit together. It returns "" if recording can simply go on. gap is true if
// changes may have been missed.
func (r *Recorder) whyStartOver(ctx context.Context, sql *pgx.Conn, systemID string) (why string, gap bool, err error) {
	if r.store.Last() == 0 {
		return "Recording started", false, nil
	}
	var known string
	r.store.View(func(st *history.State) { known = st.SystemID })
	if known != systemID {
		return "This is a different database from before", true, nil
	}
	var walStatus, confirmed string
	err = sql.QueryRow(ctx, `SELECT coalesce(wal_status, ''), coalesce(confirmed_flush_lsn, '0/0')::text
		FROM pg_replication_slots WHERE slot_name = $1`, Slot).Scan(&walStatus, &confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "The replication slot was gone, so changes may have been missed", true, nil
	}
	if err != nil {
		return "", false, err
	}
	if walStatus == "lost" {
		return "The recorder was away too long and Postgres threw away the log it needed", true, nil
	}
	// We only ever confirm positions that are on disk. If Postgres remembers a
	// later one, the end of our history has gone missing since.
	lsn, err := pglogrepl.ParseLSN(confirmed)
	if err != nil {
		return "", false, err
	}
	if uint64(lsn) > r.store.LastLSN() {
		return "The end of the history files is missing", true, nil
	}
	return "", false, nil
}

// startOver makes a new slot and a full copy of the tables that fits it.
func (r *Recorder) startOver(ctx context.Context, sql, repl *pgx.Conn, systemID, why string, gap bool) error {
	tables, skipped, err := FindTables(ctx, sql)
	if err != nil {
		return err
	}
	if len(tables) == 0 {
		return errNoTables
	}
	if gap {
		r.log.Error("THERE IS A GAP IN THE HISTORY: changes before now may be missing", "reason", why)
	}
	if len(skipped) > 0 {
		why += ". Not recording " + strings.Join(skipped, ", ")
		r.log.Warn("some tables can't be recorded", "tables", skipped)
	}
	if err := prepare(ctx, sql, tables); err != nil {
		return err
	}
	_, err = sql.Exec(ctx, `SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name = $1`, Slot)
	if err != nil {
		return err
	}
	slot, err := pglogrepl.CreateReplicationSlot(ctx, repl.PgConn(), Slot, "pgoutput", pglogrepl.CreateReplicationSlotOptions{
		Mode: pglogrepl.LogicalReplication, SnapshotAction: "EXPORT_SNAPSHOT",
	})
	if err != nil {
		return err
	}
	lsn, err := pglogrepl.ParseLSN(slot.ConsistentPoint)
	if err != nil {
		return err
	}
	// The exported snapshot lives until the next command on repl.
	st := history.NewState(systemID, tables)
	st.LSN = uint64(lsn)
	if err := copyTables(ctx, sql, slot.SnapshotName, st); err != nil {
		return err
	}
	if err := r.store.Begin(st, why, gap); err != nil {
		return storeError{err}
	}
	r.log.Info("copied the tables", "tables", len(tables), "rows", st.RowCount(), "position", lsn)
	return nil
}

// follower is the state of one run of follow.
type follower struct {
	*Recorder
	conn        *pgconn.PgConn
	dec         *decoder
	batch       []*history.Record // handed to the store since the last flush
	batchStart  time.Time
	nextConfirm time.Time
	misfit      bool
}

// follow reads the feed. The order of the steps is what keeps changes from being
// lost: write to disk, wait for the disk, and only then tell Postgres.
func (r *Recorder) follow(ctx context.Context, conn *pgconn.PgConn) error {
	f := &follower{Recorder: r, conn: conn, nextConfirm: time.Now().Add(confirmEvery)}
	r.store.View(func(st *history.State) { f.dec = newDecoder(st) })
	for {
		wait := quiet
		if len(f.batch) == 0 {
			wait = max(time.Until(f.nextConfirm), 0)
		}
		rctx, cancel := context.WithTimeout(ctx, wait)
		msg, err := conn.ReceiveMessage(rctx)
		cancel()
		switch {
		case ctx.Err() != nil: // shutting down: keep what we have
			if err := f.flush(); errors.As(err, new(storeError)) {
				return err
			}
			return ctx.Err()
		case err == nil:
			if err := f.receive(msg); err != nil {
				return err
			}
			if r.store.Pending() >= batchBytes || len(f.batch) > 0 && time.Since(f.batchStart) > batchAge {
				if err := f.flush(); err != nil {
					return err
				}
			}
		case pgconn.Timeout(err): // the feed is quiet
			if err := f.flush(); err != nil {
				return err
			}
			if time.Now().After(f.nextConfirm) {
				if err := f.confirm(); err != nil {
					return err
				}
			}
		default:
			return err
		}
	}
}

func (f *follower) receive(msg pgproto3.BackendMessage) error {
	switch m := msg.(type) {
	case *pgproto3.ErrorResponse:
		return pgconn.ErrorResponseToPgError(m)
	case *pgproto3.CopyDone:
		return errors.New("the database ended the feed")
	case *pgproto3.CopyData:
		if len(m.Data) == 0 {
			return nil
		}
		switch m.Data[0] {
		case pglogrepl.PrimaryKeepaliveMessageByteID:
			ka, err := pglogrepl.ParsePrimaryKeepaliveMessage(m.Data[1:])
			if err != nil {
				return err
			}
			return f.keepalive(ka)
		case pglogrepl.XLogDataByteID:
			x, err := pglogrepl.ParseXLogData(m.Data[1:])
			if err != nil {
				return err
			}
			parsed, err := pglogrepl.Parse(x.WALData)
			if err != nil {
				return err
			}
			recs, err := f.dec.handle(parsed, f.store.LastLSN())
			if err != nil {
				return err
			}
			return f.keep(recs)
		}
	}
	return nil
}

// keep hands records to the store. They aren't safe until the next flush.
func (f *follower) keep(recs []*history.Record) error {
	for _, rec := range recs {
		if rec.Kind == history.Stopped {
			f.log.Error("STOPPED RECORDING A TABLE: changes to it are no longer in the history", "table", rec.Table, "reason", rec.Note)
		}
		if len(f.batch) == 0 {
			f.batchStart = time.Now()
		}
		if err := f.store.Append(rec); err != nil {
			return storeError{err}
		}
		f.batch = append(f.batch, rec)
	}
	return nil
}

func (f *follower) flush() error {
	if len(f.batch) == 0 {
		return nil
	}
	if err := f.store.Sync(); err != nil {
		return storeError{err}
	}
	f.meter.captured(f.batch, time.Now())
	clear(f.batch)
	f.batch = f.batch[:0]
	if err := f.store.Mismatch(); err != nil && !f.misfit {
		f.misfit = true // once is enough
		f.log.Error("a change didn't fit the recorded tables", "first", err)
	}
	return f.confirm()
}

// confirm moves the bookmark in Postgres to what is safely on disk. It must only
// be called when nothing is waiting for a flush.
func (f *follower) confirm() error {
	f.nextConfirm = time.Now().Add(confirmEvery)
	return pglogrepl.SendStandbyStatusUpdate(context.Background(), f.conn, pglogrepl.StandbyStatusUpdate{
		WALWritePosition: pglogrepl.LSN(f.store.LastLSN()),
	})
}

// keepalive answers when Postgres asks how far we are.
//
// Its log also grows from things that don't touch our tables. If that has
// happened, the new position is written to the history as well, so that it can be
// confirmed. Otherwise Postgres would keep that log for us, and when shutting down
// it would wait for us to catch up.
func (f *follower) keepalive(ka pglogrepl.PrimaryKeepaliveMessage) error {
	if !ka.ReplyRequested {
		return nil
	}
	if f.dec.txn == nil && uint64(ka.ServerWALEnd) > f.store.LastLSN() {
		rec := &history.Record{Kind: history.Position, LSN: uint64(ka.ServerWALEnd), Time: ka.ServerTime.UTC()}
		if err := f.keep([]*history.Record{rec}); err != nil {
			return err
		}
	}
	if len(f.batch) > 0 {
		return f.flush()
	}
	return f.confirm()
}
