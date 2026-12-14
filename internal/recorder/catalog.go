package recorder

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"undo-town/internal/history"
)

// plainText makes Postgres print values the same way on every connection, so the
// first copy of a row and the same row in the change feed are equal byte for byte.
var plainText = map[string]string{
	"datestyle":          "ISO, YMD",
	"intervalstyle":      "postgres",
	"timezone":           "UTC",
	"extra_float_digits": "3",
	"bytea_output":       "hex",
	"client_encoding":    "UTF8",
}

// FindTables reads the shape of every ordinary table in the public schema. It also
// returns the tables that can't be recorded, each with the reason:
//
//   - Without a primary key, rows can't be told apart.
//   - With a generated column, Postgres 18 refuses every update and delete on the
//     table as long as it is published with its old values. Recording a table must
//     never break it, so it is left alone.
func FindTables(ctx context.Context, conn *pgx.Conn) (tables []history.Table, skipped []string, err error) {
	rows, err := conn.Query(ctx, `
		SELECT c.oid, c.relname, a.attname, format_type(a.atttypid, a.atttypmod), a.atttypid, a.atttypmod,
		       a.attnum = ANY (coalesce(i.indkey::int2[], '{}')) AS in_key, a.attgenerated <> '' AS generated
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		LEFT JOIN pg_index i ON i.indrelid = c.oid AND i.indisprimary
		WHERE c.relkind = 'r' AND c.relpersistence = 'p'
		ORDER BY c.relname, a.attnum`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var all []history.Table
	generated := map[string]bool{}
	for rows.Next() {
		var id uint32
		var table string
		var col history.Column
		var inKey, isGenerated bool
		if err := rows.Scan(&id, &table, &col.Name, &col.Type, &col.OID, &col.Mod, &inKey, &isGenerated); err != nil {
			return nil, nil, err
		}
		if len(all) == 0 || all[len(all)-1].Name != table {
			all = append(all, history.Table{ID: id, Name: table})
		}
		t := &all[len(all)-1]
		if inKey {
			t.Key = append(t.Key, len(t.Columns))
		}
		t.Columns = append(t.Columns, col)
		generated[table] = generated[table] || isGenerated
	}
	for _, t := range all {
		switch {
		case len(t.Key) == 0:
			skipped = append(skipped, t.Name+" (it has no primary key)")
		case generated[t.Name]:
			skipped = append(skipped, t.Name+" (it has a generated column)")
		default:
			tables = append(tables, t)
		}
	}
	return tables, skipped, rows.Err()
}

// prepare asks Postgres to publish changes to the given tables, with old values.
// This is all the setup the database needs: no triggers and no extra columns.
func prepare(ctx context.Context, conn *pgx.Conn, tables []history.Table) error {
	var names []string
	for _, t := range tables {
		name := pgx.Identifier{"public", t.Name}.Sanitize()
		names = append(names, name)
		var identity string
		if err := conn.QueryRow(ctx, `SELECT relreplident::text FROM pg_class WHERE oid = $1::text::regclass`, name).Scan(&identity); err != nil {
			return err
		}
		if identity != "f" {
			if _, err := conn.Exec(ctx, "ALTER TABLE "+name+" REPLICA IDENTITY FULL"); err != nil {
				return err
			}
		}
	}
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_publication WHERE pubname = $1)`, Publication).Scan(&exists); err != nil {
		return err
	}
	list := strings.Join(names, ", ")
	sql := "CREATE PUBLICATION " + Publication + " FOR TABLE " + list
	if exists {
		sql = "ALTER PUBLICATION " + Publication + " SET TABLE " + list
	}
	_, err := conn.Exec(ctx, sql)
	return err
}

// copyTables reads every row as it was at an exported snapshot. That snapshot
// belongs to the exact log position where the replication slot starts, so the
// copy and the feed fit together with no overlap and nothing missing.
func copyTables(ctx context.Context, conn *pgx.Conn, snapshot string, st *history.State) error {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET TRANSACTION SNAPSHOT '"+snapshot+"'"); err != nil {
		return err
	}
	for _, t := range st.Tables {
		var cols []string
		for _, c := range t.Columns {
			cols = append(cols, pgx.Identifier{c.Name}.Sanitize())
		}
		// The plain query protocol returns values as text, in the same format
		// as the change feed. (A cast to text would print true as "true"
		// where the feed says "t".)
		res := conn.PgConn().Exec(ctx, "SELECT "+strings.Join(cols, ", ")+" FROM "+pgx.Identifier{"public", t.Name}.Sanitize())
		for res.NextResult() {
			rr := res.ResultReader()
			for rr.NextRow() {
				vals := rr.Values()
				row := make(history.Row, len(vals))
				for i, v := range vals {
					if v == nil {
						row[i] = history.Null
					} else {
						row[i] = history.Text(string(v))
					}
				}
				t.Rows[t.KeyOf(row)] = row
			}
		}
		if err := res.Close(); err != nil {
			return fmt.Errorf("copying %s: %w", t.Name, err)
		}
	}
	return tx.QueryRow(ctx, "SELECT now()").Scan(&st.Time)
}

// CopyNow reads every recorded table as it is right now, all at one moment, in
// the same form as the history. Checks use it to compare the history with the
// real thing.
func CopyNow(ctx context.Context, url string) (*history.State, error) {
	conn, err := connect(ctx, url, "undo-town check", false)
	if err != nil {
		return nil, err
	}
	defer hangUp(conn)
	tables, _, err := FindTables(ctx, conn)
	if err != nil {
		return nil, err
	}
	other, err := connect(ctx, url, "undo-town check", false)
	if err != nil {
		return nil, err
	}
	defer hangUp(other)
	tx, err := other.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var snapshot string
	if err := tx.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return nil, err
	}
	st := history.NewState("", tables)
	return st, copyTables(ctx, conn, snapshot, st)
}

// Connect opens an ordinary connection on which values look exactly like the ones
// in the history. The name is what Postgres shows in pg_stat_activity.
func Connect(ctx context.Context, url, name string) (*pgx.Conn, error) {
	return connect(ctx, url, name, false)
}

func connect(ctx context.Context, url, name string, replication bool) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	for k, v := range plainText {
		cfg.RuntimeParams[k] = v
	}
	cfg.RuntimeParams["application_name"] = name
	cfg.ConnectTimeout = 5 * time.Second
	if replication {
		cfg.RuntimeParams["replication"] = "database"
		cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	}
	return pgx.ConnectConfig(ctx, cfg)
}
