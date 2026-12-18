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
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

const schemaVersion = "1"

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
	if err := s.SetKV(context.Background(), "schema_version", schemaVersion); err != nil {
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
	return nil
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

// Owner returns the owner's JID ("" until paired or replayed).
func (s *Store) Owner(ctx context.Context) (string, error) { return s.KV(ctx, "owner_jid") }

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
