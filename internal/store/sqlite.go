package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"engram/internal/core"
	"engram/internal/protocol"
)

const (
	driverName = "sqlite"
	dirPerm    = 0o750
)

var pragmas = []string{
	"PRAGMA journal_mode = WAL;",
	"PRAGMA synchronous = NORMAL;",
	"PRAGMA foreign_keys = ON;",
	"PRAGMA busy_timeout = 5000;",
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS namespaces (
	path TEXT PRIMARY KEY,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS memories (
	namespace TEXT NOT NULL,
	id INTEGER NOT NULL,
	date TEXT NOT NULL,
	text TEXT NOT NULL,
	PRIMARY KEY (namespace, id),
	FOREIGN KEY (namespace) REFERENCES namespaces(path)
);

CREATE TABLE IF NOT EXISTS tree_nodes (
	namespace TEXT NOT NULL,
	size INTEGER NOT NULL,
	idx INTEGER NOT NULL,
	summary TEXT NOT NULL,
	PRIMARY KEY (namespace, size, idx),
	FOREIGN KEY (namespace) REFERENCES namespaces(path)
);

CREATE TABLE IF NOT EXISTS namespace_config (
	namespace TEXT NOT NULL,
	key TEXT NOT NULL,
	value INTEGER NOT NULL,
	PRIMARY KEY (namespace, key),
	FOREIGN KEY (namespace) REFERENCES namespaces(path)
);
`

// SQLiteStore persists namespaces, append-only logs, summaries, and knobs in SQLite.
type SQLiteStore struct {
	db *sql.DB
}

// Open opens or creates the SQLite database at path and applies WAL pragmas and schema.
func Open(path string) (*SQLiteStore, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, dirPerm); err != nil {
				return nil, fmt.Errorf("create database directory: %w", err)
			}
		}
	}

	db, err := sql.Open(driverName, buildDSN(path))
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}

	// Keep one permanent connection so writes serialize cleanly and pragmas persist.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(0)
	db.SetConnMaxLifetime(0)

	for _, pragma := range pragmas {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", pragma, err)
		}
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize schema: %w", err)
	}

	return &SQLiteStore{db: db}, nil
}

// Close closes the underlying SQLite database handle.
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// InitNamespace creates ns when absent and returns its memory count and config.
func (s *SQLiteStore) InitNamespace(ctx context.Context, ns string) (core.InitResult, error) {
	var out core.InitResult
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			"INSERT OR IGNORE INTO namespaces (path, created_at) VALUES (?, ?)",
			ns,
			time.Now().UTC().Format(time.RFC3339),
		)
		if err != nil {
			return err
		}

		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}

		count, err := queryLogLen(ctx, tx, ns)
		if err != nil {
			return err
		}

		cfg, err := queryConfig(ctx, tx, ns)
		if err != nil {
			return err
		}

		out = core.InitResult{Created: affected > 0, MemoryCount: count, Config: cfg}
		return nil
	})

	return out, err
}

// ListNamespaces returns sorted namespace paths under prefix.
func (s *SQLiteStore) ListNamespaces(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	err := s.withTx(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) error {
		var (
			rows *sql.Rows
			err  error
		)

		if prefix == "/" {
			rows, err = tx.QueryContext(ctx, "SELECT path FROM namespaces ORDER BY path ASC")
		} else {
			// ASCII '0' (0x30) follows '/' (0x2F) directly for an exact B-tree range scan.
			rows, err = tx.QueryContext(
				ctx,
				"SELECT path FROM namespaces WHERE path = ? OR (path >= ? AND path < ?) ORDER BY path ASC",
				prefix,
				prefix+"/",
				prefix+"0",
			)
		}
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				return err
			}
			out = append(out, path)
		}
		return rows.Err()
	})

	return out, err
}

// DeleteNamespace removes ns and all of its memories, summaries, and configuration atomically.
func (s *SQLiteStore) DeleteNamespace(ctx context.Context, ns string) error {
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		exists, err := queryNSExists(ctx, tx, ns)
		if err != nil {
			return err
		}
		if !exists {
			return core.NewError(core.ErrNotFound, "No namespace at %s.", ns)
		}

		// Clear child tables before namespaces because their foreign keys do not cascade.
		childDeletes := []string{
			"DELETE FROM memories WHERE namespace = ?",
			"DELETE FROM tree_nodes WHERE namespace = ?",
			"DELETE FROM namespace_config WHERE namespace = ?",
		}
		for _, stmt := range childDeletes {
			if _, err := tx.ExecContext(ctx, stmt, ns); err != nil {
				return err
			}
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM namespaces WHERE path = ?", ns)
		return err
	})
}

// ReadTx runs fn against a consistent read-only snapshot of namespace ns.
func (s *SQLiteStore) ReadTx(ctx context.Context, ns string, fn func(core.ReadView) error) error {
	return s.withTx(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) error {
		exists, err := queryNSExists(ctx, tx, ns)
		if err != nil {
			return err
		}
		return fn(&sqliteView{ctx: ctx, tx: tx, ns: ns, exists: exists})
	})
}

// AppendMemories appends items atomically and assigns dense sequential IDs.
func (s *SQLiteStore) AppendMemories(
	ctx context.Context,
	ns string,
	items []protocol.ImportItem,
	mode core.DateCheckMode,
) (int, int, error) {
	var baseID, total int
	err := s.writeNS(ctx, ns, func(tx *sql.Tx) error {
		var err error
		baseID, err = queryLogLen(ctx, tx, ns)
		if err != nil {
			return err
		}

		if mode == core.DateCheckMonotonic && baseID > 0 {
			var lastDate string
			err = tx.QueryRowContext(
				ctx,
				"SELECT date FROM memories WHERE namespace = ? AND id = ?",
				ns,
				baseID-1,
			).Scan(&lastDate)
			if err != nil {
				return err
			}
			if items[0].Date < lastDate {
				return core.NewError(
					core.ErrInvalid,
					"item 1: date %s precedes the previous memory (%s).",
					items[0].Date,
					lastDate,
				)
			}
		}

		stmt, err := tx.PrepareContext(ctx, "INSERT INTO memories (namespace, id, date, text) VALUES (?, ?, ?, ?)")
		if err != nil {
			return err
		}
		defer stmt.Close()

		for idx, item := range items {
			if _, err := stmt.ExecContext(ctx, ns, baseID+idx, item.Date, item.Text); err != nil {
				return err
			}
		}

		total = baseID + len(items)
		return nil
	})

	return baseID, total, err
}

// PutSummary stores one summary node only when it is the next dense node at its level.
func (s *SQLiteStore) PutSummary(ctx context.Context, ns string, blk core.Block, summary string) (core.PutStatus, error) {
	status := core.PutSaved
	err := s.writeNS(ctx, ns, func(tx *sql.Tx) error {
		size := blk.Size()
		idx := blk.Lo / size

		var dummy int
		err := tx.QueryRowContext(
			ctx,
			"SELECT 1 FROM tree_nodes WHERE namespace = ? AND size = ? AND idx = ?",
			ns,
			size,
			idx,
		).Scan(&dummy)
		if err == nil {
			status = core.PutAlreadySettled
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		total, err := queryLogLen(ctx, tx, ns)
		if err != nil {
			return err
		}
		if blk.Hi > total {
			status = core.PutWrongOrder
			return nil
		}

		have, err := queryLevelCount(ctx, tx, ns, size)
		if err != nil {
			return err
		}
		if have != idx {
			status = core.PutWrongOrder
			return nil
		}

		if size > 2 {
			childSize := size / 2
			childHave, err := queryLevelCount(ctx, tx, ns, childSize)
			if err != nil {
				return err
			}
			if childHave < blk.Hi/childSize {
				status = core.PutWrongOrder
				return nil
			}
		}

		_, err = tx.ExecContext(
			ctx,
			"INSERT INTO tree_nodes (namespace, size, idx, summary) VALUES (?, ?, ?, ?)",
			ns,
			size,
			idx,
			summary,
		)
		return err
	})

	return status, err
}

// DropSummaries deletes blk and every later or higher summary to preserve dense prefixes.
func (s *SQLiteStore) DropSummaries(ctx context.Context, ns string, blk core.Block) ([]core.Block, error) {
	var gone []core.Block
	err := s.writeNS(ctx, ns, func(tx *sql.Tx) error {
		total, err := queryLogLen(ctx, tx, ns)
		if err != nil {
			return err
		}

		for size := blk.Size(); size <= total; size *= 2 {
			k := blk.Lo / size
			n, err := queryLevelCount(ctx, tx, ns, size)
			if err != nil {
				return err
			}
			if n <= k {
				continue
			}

			for i := k; i < n; i++ {
				gone = append(gone, core.Block{Lo: i * size, Hi: (i + 1) * size})
			}

			_, err = tx.ExecContext(
				ctx,
				"DELETE FROM tree_nodes WHERE namespace = ? AND size = ? AND idx >= ?",
				ns,
				size,
				k,
			)
			if err != nil {
				return err
			}
		}
		return nil
	})

	return gone, err
}

// UpdateConfig writes or deletes per-namespace knob overrides and returns the new Config.
func (s *SQLiteStore) UpdateConfig(ctx context.Context, ns string, updates map[string]*int) (core.Config, error) {
	var cfg core.Config
	err := s.writeNS(ctx, ns, func(tx *sql.Tx) error {
		for key, valPtr := range updates {
			var err error
			if valPtr == nil {
				_, err = tx.ExecContext(ctx, "DELETE FROM namespace_config WHERE namespace = ? AND key = ?", ns, key)
			} else {
				_, err = tx.ExecContext(
					ctx,
					"INSERT INTO namespace_config (namespace, key, value) VALUES (?, ?, ?) ON CONFLICT(namespace, key) DO UPDATE SET value = excluded.value",
					ns,
					key,
					*valPtr,
				)
			}
			if err != nil {
				return err
			}
		}

		var err error
		cfg, err = queryConfig(ctx, tx, ns)
		return err
	})

	return cfg, err
}

func (s *SQLiteStore) withTx(ctx context.Context, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) writeNS(ctx context.Context, ns string, fn func(*sql.Tx) error) error {
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		exists, err := queryNSExists(ctx, tx, ns)
		if err != nil {
			return err
		}
		if !exists {
			return core.NewHintError(core.ErrNotFound, protocol.HintInit, "", "No memory at %s.", ns)
		}
		return fn(tx)
	})
}

type sqliteView struct {
	ctx    context.Context
	tx     *sql.Tx
	ns     string
	exists bool
}

func (v *sqliteView) Exists() bool                 { return v.exists }
func (v *sqliteView) Config() (core.Config, error) { return queryConfig(v.ctx, v.tx, v.ns) }
func (v *sqliteView) LogLen() (int, error)         { return queryLogLen(v.ctx, v.tx, v.ns) }

func (v *sqliteView) LogGet(id int) (protocol.Entry, error) {
	var e protocol.Entry
	err := v.tx.QueryRowContext(
		v.ctx,
		"SELECT id, date, text FROM memories WHERE namespace = ? AND id = ?",
		v.ns,
		id,
	).Scan(&e.ID, &e.Date, &e.Text)
	return e, err
}

func (v *sqliteView) LogSlice(lo, hi int) ([]protocol.Entry, error) {
	rows, err := v.tx.QueryContext(
		v.ctx,
		"SELECT id, date, text FROM memories WHERE namespace = ? AND id >= ? AND id < ? ORDER BY id ASC",
		v.ns,
		lo,
		hi,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]protocol.Entry, 0, hi-lo)
	for rows.Next() {
		var e protocol.Entry
		if err := rows.Scan(&e.ID, &e.Date, &e.Text); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (v *sqliteView) LogScan(fn func(protocol.Entry) error) error {
	rows, err := v.tx.QueryContext(
		v.ctx,
		"SELECT id, date, text FROM memories WHERE namespace = ? ORDER BY id ASC",
		v.ns,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var e protocol.Entry
		if err := rows.Scan(&e.ID, &e.Date, &e.Text); err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (v *sqliteView) TreeGet(blk core.Block) (string, bool, error) {
	size := blk.Size()
	var summary string
	err := v.tx.QueryRowContext(
		v.ctx,
		"SELECT summary FROM tree_nodes WHERE namespace = ? AND size = ? AND idx = ?",
		v.ns,
		size,
		blk.Lo/size,
	).Scan(&summary)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return summary, err == nil, err
}

func (v *sqliteView) TreeCounts() (map[int]int, error) {
	rows, err := v.tx.QueryContext(
		v.ctx,
		"SELECT size, COUNT(*) FROM tree_nodes WHERE namespace = ? GROUP BY size",
		v.ns,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[int]int)
	for rows.Next() {
		var size, count int
		if err := rows.Scan(&size, &count); err != nil {
			return nil, err
		}
		counts[size] = count
	}
	return counts, rows.Err()
}

func queryNSExists(ctx context.Context, tx *sql.Tx, ns string) (bool, error) {
	var dummy int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM namespaces WHERE path = ?", ns).Scan(&dummy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func queryLogLen(ctx context.Context, tx *sql.Tx, ns string) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories WHERE namespace = ?", ns).Scan(&count)
	return count, err
}

func queryLevelCount(ctx context.Context, tx *sql.Tx, ns string, size int) (int, error) {
	var count int
	err := tx.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM tree_nodes WHERE namespace = ? AND size = ?",
		ns,
		size,
	).Scan(&count)
	return count, err
}

func queryConfig(ctx context.Context, tx *sql.Tx, ns string) (core.Config, error) {
	rows, err := tx.QueryContext(ctx, "SELECT key, value FROM namespace_config WHERE namespace = ?", ns)
	if err != nil {
		return core.Config{}, err
	}
	defer rows.Close()

	over := make(map[string]int)
	for rows.Next() {
		var key string
		var val int
		if err := rows.Scan(&key, &val); err != nil {
			return core.Config{}, err
		}
		over[key] = val
	}
	if err := rows.Err(); err != nil {
		return core.Config{}, err
	}

	return core.ApplyOverrides(over), nil
}

func buildDSN(path string) string {
	if path == ":memory:" || strings.HasPrefix(path, "file:") {
		return path
	}
	return fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
		path,
	)
}
