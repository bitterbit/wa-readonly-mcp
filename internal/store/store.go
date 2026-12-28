// Package store is the SQLite layer (app.db): schema, ingest (model.Sink), and the queries
// other packages use. It is part of the contract; changes go through the lead.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

//go:embed schema.sql
var schema string

const schemaVersion = "1"

// kv keys.
const (
	keySchemaVersion = "schema_version"
	keyAdminJID      = "admin_jid"
)

type Store struct {
	db *sql.DB
}

// Open opens (or creates) app.db at path with mode 0600 and applies the schema.
func Open(path string) (*Store, error) {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, err
	} else {
		f.Close()
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	// One connection: SQLite has one writer anyway, and this avoids SQLITE_BUSY entirely.
	db.SetMaxOpenConns(1)
	if err := applySchema(db); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.SetKV(context.Background(), keySchemaVersion, schemaVersion); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// OpenMemory opens a throwaway in-memory store, for tests and the smoke script.
func OpenMemory() (*Store, error) {
	db, err := sql.Open("sqlite", "file::memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := applySchema(db); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// applySchema creates missing tables, then adds columns that older databases lack.
// CREATE TABLE IF NOT EXISTS never changes an existing table, so each new column needs a line here.
func applySchema(db *sql.DB) error {
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	for _, c := range []struct{ table, column, def string }{
		{"agents", "can_promote", "INTEGER NOT NULL DEFAULT 0"},
		{"agents", "can_promote_temp", "INTEGER NOT NULL DEFAULT 0"},
		{"labels", "expires_at", "INTEGER NOT NULL DEFAULT 0"},
		{"messages", "unread", "INTEGER NOT NULL DEFAULT 0"}, // messages from before count as read
	} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", c.table, c.column, err)
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.column + ` ` + c.def); err != nil {
				return fmt.Errorf("migrate %s.%s: %w", c.table, c.column, err)
			}
		}
	}
	// The tier "inner" was renamed "priority".
	for _, q := range []string{
		`UPDATE labels SET tier = 'priority' WHERE tier = 'inner'`,
		`UPDATE agents SET min_tier = 'priority' WHERE min_tier = 'inner'`,
	} {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("rename inner to priority: %w", err)
		}
	}
	// "owner" was renamed "admin". The old labels table's CHECK allows only "owner", so it is rebuilt.
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'labels'`).Scan(&ddl); err != nil {
		return fmt.Errorf("rename owner to admin: %w", err)
	}
	if strings.Contains(ddl, "'owner'") {
		if err := renameOwner(db); err != nil {
			return fmt.Errorf("rename owner to admin: %w", err)
		}
	}
	return nil
}

// renameOwner rewrites "owner" as "admin" in labels, audit rows (actor and label JSON) and the kv key.
func renameOwner(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`ALTER TABLE labels RENAME TO labels_old`, nil},
		{schema, nil}, // creates the new labels table
		{`INSERT INTO labels(jid, tier, source, set_by, reason, set_at) SELECT jid, tier, CASE source WHEN 'owner' THEN ? ELSE source END,
			CASE set_by WHEN 'owner' THEN ? ELSE set_by END, reason, set_at FROM labels_old`, []any{model.SourceAdmin, model.ActorAdmin}},
		{`DROP TABLE labels_old`, nil},
		{`UPDATE audit SET actor = ? WHERE actor = 'owner'`, []any{model.ActorAdmin}},
		{`UPDATE audit SET detail = replace(replace(detail, '"source":"owner"', '"source":"admin"'), '"set_by":"owner"', '"set_by":"admin"')
			WHERE detail LIKE '%"owner"%'`, nil},
		{`UPDATE kv SET key = ? WHERE key = 'owner_jid'`, []any{keyAdminJID}},
	} {
		if _, err := tx.Exec(q.sql, q.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

// DB gives packages that own their own tables (events: webhook_*) direct access.
// Don't use it to write to tables owned by the store.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) KV(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetKV(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO kv(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Admin returns the admin's JID ("" until paired or replayed).
func (s *Store) Admin(ctx context.Context) (string, error) { return s.KV(ctx, keyAdminJID) }

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
