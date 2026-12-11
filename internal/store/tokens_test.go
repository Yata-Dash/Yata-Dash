package store

import (
	"path/filepath"
	"testing"
)

// TestTokenAccessMigration: a token made before tokens had permissions keeps
// what it could do then, and gains nothing.
func TestTokenAccessMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP TABLE api_tokens`,
		`CREATE TABLE api_tokens (id TEXT PRIMARY KEY, name TEXT NOT NULL, prefix TEXT NOT NULL,
			hash TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL DEFAULT 0)`,
		`INSERT INTO api_tokens (id, name, prefix, hash, created_at) VALUES ('x', 'Widget', 'yata_1', 'h', 1000)`,
	} {
		if _, err := db.sql.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, ok, err := db.APITokenByHash("h")
	if err != nil || !ok || got.Name != "Widget" || got.Access != "summary,highlights,history" {
		t.Errorf("old token = %+v (%v, %v)", got, ok, err)
	}
}
